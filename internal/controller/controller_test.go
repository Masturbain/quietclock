package controller

import (
	"testing"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/hardware"
)

func TestMicroSpikeAbsorbedWithoutTurbo(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = "quiet"
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 48.0

	ctrl, err := New(cfg, "", mock, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	// Idle baseline
	mock.ManualLoad = 8
	mock.ManualSingle = 15
	ctrl.Step(now)
	st := ctrl.Status()
	if st.Phase != PhaseCruise {
		t.Fatalf("expected CRUISE phase at idle, got %s", st.Phase)
	}
	if mock.TurboEnabled {
		t.Fatal("expected turbo disabled while cruising in quiet profile")
	}

	// Brief 600ms spike (less than 1200ms BoostDelayMS)
	mock.ManualLoad = 65
	mock.ManualSingle = 90
	ctrl.Step(now.Add(300 * time.Millisecond))
	ctrl.Step(now.Add(600 * time.Millisecond))
	st = ctrl.Status()
	if st.Phase != PhaseArming {
		t.Fatalf("expected ARMING phase during brief spike, got %s", st.Phase)
	}
	if mock.TurboEnabled {
		t.Fatal("expected turbo to remain OFF during brief 600ms micro-spike")
	}

	// Load drops back down — spike completely absorbed!
	mock.ManualLoad = 10
	mock.ManualSingle = 18
	ctrl.Step(now.Add(900 * time.Millisecond))
	st = ctrl.Status()
	if st.Phase != PhaseCruise {
		t.Fatalf("expected return to CRUISE after micro-spike, got %s", st.Phase)
	}
}

func TestSustainedLoadRampsUpAndThermalGuardProtects(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = "quiet" // TargetTempC = 64, BoostDelayMS = 1200
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 52.0
	mock.ManualLoad = 75
	mock.ManualSingle = 95

	ctrl, err := New(cfg, "", mock, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	// Step past BoostDelayMS (1200ms) + ramp time
	for i := 0; i <= 10; i++ {
		ctrl.Step(now.Add(time.Duration(i*300) * time.Millisecond))
	}

	st := ctrl.Status()
	if st.Phase != PhaseBoost {
		t.Fatalf("expected BOOST phase after sustained load, got %s", st.Phase)
	}
	if !mock.TurboEnabled {
		t.Fatal("expected dynamic turbo to enable during sustained real load")
	}
	if st.PCoreCapPct <= cfg.Profiles["quiet"].PCoreCruisePct {
		t.Fatalf("expected P-core ceiling to ramp above cruise (%.1f%%), got %.1f%%",
			cfg.Profiles["quiet"].PCoreCruisePct, st.PCoreCapPct)
	}
	peakCap := st.PCoreCapPct

	// Now simulate temperature climbing above TargetTempC (64C -> 71C)
	mock.ManualTempC = 71.0
	for i := 11; i <= 16; i++ {
		ctrl.Step(now.Add(time.Duration(i*300) * time.Millisecond))
	}
	st = ctrl.Status()
	if st.Phase != PhaseThermal {
		t.Fatalf("expected THERMAL phase when temp=71C > 64C, got %s", st.Phase)
	}
	if st.PCoreCapPct >= peakCap {
		t.Fatalf("expected thermal guard to reduce P-core cap below %.1f%%, got %.1f%%", peakCap, st.PCoreCapPct)
	}

	// Cool below TargetTempC - HysteresisC (64 - 3 = 61C -> 57C) and verify recovery
	throttledCap := st.PCoreCapPct
	mock.ManualTempC = 57.0
	for i := 17; i <= 25; i++ {
		ctrl.Step(now.Add(time.Duration(i*300) * time.Millisecond))
	}
	st = ctrl.Status()
	if st.PCoreCapPct <= throttledCap {
		t.Fatalf("expected P-core cap to recover above %.1f%% after cooling, got %.1f%%", throttledCap, st.PCoreCapPct)
	}
}

func TestPauseAndShutdownRestoreHardware(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = "silent"
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 45.0

	ctrl, err := New(cfg, "", mock, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}
	ctrl.Step(time.Now())
	if mock.TurboEnabled {
		t.Fatal("expected silent profile to disable turbo")
	}
	if mock.Cores[0].CapFreqKHz >= 4400000 {
		t.Fatalf("expected silent profile to cap P-core below 4.4GHz, got %d", mock.Cores[0].CapFreqKHz)
	}

	// Pause should restore stock 4.4GHz and turbo
	if err := ctrl.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	if !mock.TurboEnabled || mock.Cores[0].CapFreqKHz != 4400000 {
		t.Fatalf("expected pause to restore stock hardware, got turbo=%v cap=%d", mock.TurboEnabled, mock.Cores[0].CapFreqKHz)
	}

	// Resume re-applies silent profile
	if err := ctrl.SetPaused(false); err != nil {
		t.Fatal(err)
	}
	ctrl.Step(time.Now().Add(time.Second))
	if mock.TurboEnabled {
		t.Fatal("expected resume to re-disable turbo in silent profile")
	}

	// Shutdown restores stock hardware
	ctrl.Shutdown()
	if !mock.TurboEnabled || mock.Cores[0].CapFreqKHz != 4400000 {
		t.Fatalf("expected Shutdown to restore stock hardware, got turbo=%v cap=%d", mock.TurboEnabled, mock.Cores[0].CapFreqKHz)
	}
}
