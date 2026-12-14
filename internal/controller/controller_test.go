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
	mock.ManualTempC = 68.0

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
	if !mock.FanManual {
		t.Fatal("expected fan controller active in curve mode")
	}
	if mock.PlatformProfile != "low-power" {
		t.Fatalf("expected platform_profile=low-power in silent, got %q", mock.PlatformProfile)
	}

	// Pause should restore stock 4.4GHz, turbo, BIOS auto fan, and original platform_profile
	if err := ctrl.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	if !mock.TurboEnabled || mock.Cores[0].CapFreqKHz != 4400000 || mock.FanManual || mock.PlatformProfile != "balanced" {
		t.Fatalf("expected pause to restore stock hardware & fans, got turbo=%v cap=%d fanManual=%v pp=%q",
			mock.TurboEnabled, mock.Cores[0].CapFreqKHz, mock.FanManual, mock.PlatformProfile)
	}

	// Resume re-applies silent profile
	if err := ctrl.SetPaused(false); err != nil {
		t.Fatal(err)
	}
	ctrl.Step(time.Now().Add(time.Second))
	if mock.TurboEnabled || !mock.FanManual {
		t.Fatalf("expected resume to re-apply silent profile & fan curve")
	}

	// Shutdown restores stock hardware & fans
	ctrl.Shutdown()
	if !mock.TurboEnabled || mock.Cores[0].CapFreqKHz != 4400000 || mock.FanManual || mock.PlatformProfile != "balanced" {
		t.Fatalf("expected Shutdown to restore stock hardware & fans, got turbo=%v cap=%d fanManual=%v pp=%q",
			mock.TurboEnabled, mock.Cores[0].CapFreqKHz, mock.FanManual, mock.PlatformProfile)
	}
}

func TestFanCurveHysteresisAndMaxCap(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = "quiet" // FanMaxPct = 45, curve hits 75% at 84C
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 80.0

	ctrl, err := New(cfg, "", mock, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for i := 0; i < 10; i++ {
		ctrl.Step(now.Add(time.Duration(i*500) * time.Millisecond))
	}
	st := ctrl.Status()
	if st.FanTargetPct != 45 {
		t.Fatalf("expected FanTargetPct capped at FanMaxPct=45%%, got %.1f%%", st.FanTargetPct)
	}
	if st.FanAppliedPct < 40 || !mock.FanManual {
		t.Fatalf("expected fan ramp up toward 45%%, got applied=%.1f manual=%v", st.FanAppliedPct, mock.FanManual)
	}

	// Small temperature dip within hysteresis (80C -> 77.5C, delta 2.5C < 4C) must not drop fan target
	mock.ManualTempC = 77.5
	ctrl.Step(now.Add(5500 * time.Millisecond))
	st2 := ctrl.Status()
	if st2.FanTargetPct != 45 {
		t.Fatalf("expected hysteresis to hold fan target at 45%% on small 2.5C dip, got %.1f%%", st2.FanTargetPct)
	}

	// Significant cooldown (80C -> 60C) must lower fan speed smoothly
	mock.ManualTempC = 60.0
	// The fan holds first, then slows gently, so give it a full minute.
	for i := 0; i < 120; i++ {
		ctrl.Step(now.Add(time.Duration(6000+i*500) * time.Millisecond))
	}
	st3 := ctrl.Status()
	if st3.FanTargetPct >= 45 || st3.FanAppliedPct >= 40 {
		t.Fatalf("expected fan to spin down after significant cooling, got target=%.1f applied=%.1f",
			st3.FanTargetPct, st3.FanAppliedPct)
	}
}

func TestFanCriticalAndEmergencySafetyOverrides(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = "silent" // FanMaxPct = 25%
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 89.5 // >= CriticalTempC (88C), < EmergencyTempC (92C)

	ctrl, err := New(cfg, "", mock, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for i := 0; i < 8; i++ {
		ctrl.Step(now.Add(time.Duration(i*500) * time.Millisecond))
	}
	st := ctrl.Status()
	if st.FanTargetPct <= 25 {
		t.Fatalf("expected critical temp override to bypass silent FanMaxPct=25%%, got %.1f%%", st.FanTargetPct)
	}

	// Push to emergency threshold (93C >= 92C)
	mock.ManualTempC = 93.0
	for i := 0; i < 8; i++ {
		ctrl.Step(now.Add(4000*time.Millisecond + time.Duration(i*300)*time.Millisecond))
	}
	st = ctrl.Status()
	if st.Phase != PhaseEmergency || !st.FanEmergency || st.FanAppliedPct != 100 || mock.FanTargetPct != 100 {
		t.Fatalf("expected emergency 100%% fan & PhaseEmergency, got phase=%s emerg=%v fan=%.1f mockFan=%.1f",
			st.Phase, st.FanEmergency, st.FanAppliedPct, mock.FanTargetPct)
	}
	if st.ThermalPenaltyPct != 70 {
		t.Fatalf("expected max CPU thermal trim (70%%) during emergency, got %.1f%%", st.ThermalPenaltyPct)
	}

	// Cool below EmergencyTempC - 5 (86C <= 87C) -> exits emergency
	mock.ManualTempC = 86.0
	ctrl.Step(now.Add(6500 * time.Millisecond))
	st = ctrl.Status()
	if st.FanEmergency || st.Phase == PhaseEmergency {
		t.Fatalf("expected emergency to clear below 87C, got phase=%s emerg=%v", st.Phase, st.FanEmergency)
	}
}

type zeroTempBackend struct {
	*hardware.MockBackend
	autoCalls int
}

func (z *zeroTempBackend) ReadTelemetry() (hardware.Telemetry, error) {
	tel, err := z.MockBackend.ReadTelemetry()
	tel.PackageTempC = 0
	return tel, err
}

func (z *zeroTempBackend) SetFanAuto() error {
	z.autoCalls++
	return z.MockBackend.SetFanAuto()
}

func TestMissingTempSensorRestoresFanAuto(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = "quiet"
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 65.0

	zb := &zeroTempBackend{MockBackend: mock}
	ctrl, err := New(cfg, "", zb, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}

	// Force manual fan active first, then feed 10 zero-temp ticks
	ctrl.mu.Lock()
	ctrl.fanManualActive = true
	ctrl.mu.Unlock()

	now := time.Now()
	for i := 0; i < 10; i++ {
		ctrl.Step(now.Add(time.Duration(i*300) * time.Millisecond))
	}
	if zb.autoCalls == 0 || mock.FanManual {
		t.Fatalf("expected SetFanAuto after 10 missing temp ticks, autoCalls=%d fanManual=%v", zb.autoCalls, mock.FanManual)
	}
}

func TestFanModeCycleAndSetMax(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = "silent"
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 50.0

	ctrl, err := New(cfg, "", mock, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}
	ctrl.Step(time.Now())

	// curve -> fixed -> auto -> curve
	m1, err := ctrl.CycleFanMode()
	if err != nil || m1 != config.FanModeFixed {
		t.Fatalf("expected fixed, got %s (%v)", m1, err)
	}
	m2, err := ctrl.CycleFanMode()
	if err != nil || m2 != config.FanModeAuto {
		t.Fatalf("expected auto, got %s (%v)", m2, err)
	}
	m3, err := ctrl.CycleFanMode()
	if err != nil || m3 != config.FanModeCurve {
		t.Fatalf("expected curve, got %s (%v)", m3, err)
	}

	fixed := 60.0
	if err := ctrl.SetFanMode(config.FanModeFixed, &fixed); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 1; i <= 15; i++ {
		ctrl.Step(now.Add(time.Duration(i*500) * time.Millisecond))
	}
	st := ctrl.Status()
	if st.FanMode != config.FanModeFixed || st.FanAppliedPct < 55 {
		t.Fatalf("expected fixed 60%% fan applied, got mode=%s applied=%.1f", st.FanMode, st.FanAppliedPct)
	}
}

type gpuTempBackend struct {
	*hardware.MockBackend
	gpuTempC float64
}

func (g *gpuTempBackend) ReadTelemetry() (hardware.Telemetry, error) {
	tel, err := g.MockBackend.ReadTelemetry()
	tel.GPUTempC = g.gpuTempC
	return tel, err
}

func TestGPUTempDrivesFanSafetyAndCurve(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = "silent" // FanMaxPct = 25%
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 42.0 // CPU package stays cool

	gb := &gpuTempBackend{MockBackend: mock, gpuTempC: 40.0}
	ctrl, err := New(cfg, "", gb, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	// 1. Hot GPU (75C) with cool CPU (42C) drives silent fan curve up to cap (25%)
	gb.gpuTempC = 75.0
	for i := 0; i < 12; i++ {
		ctrl.Step(now.Add(time.Duration(i*500) * time.Millisecond))
	}
	st := ctrl.Status()
	if st.FanTargetPct < 20 {
		t.Fatalf("expected GPU temp 75C to drive fan target near silent max 25%%, got %.1f%%", st.FanTargetPct)
	}

	// 2. GPU hits critical zone (89.5C >= 88C) -> bypasses silent FanMaxPct=25%
	gb.gpuTempC = 89.5
	for i := 12; i < 20; i++ {
		ctrl.Step(now.Add(time.Duration(i*500) * time.Millisecond))
	}
	st = ctrl.Status()
	if st.FanTargetPct <= 25 {
		t.Fatalf("expected GPU critical temp 89.5C to bypass silent FanMaxPct=25%%, got %.1f%%", st.FanTargetPct)
	}

	// 3. GPU hits emergency zone (94C >= 92C) -> 100% emergency override
	gb.gpuTempC = 94.0
	for i := 0; i < 6; i++ {
		ctrl.Step(now.Add(10*time.Second + time.Duration(i*500)*time.Millisecond))
	}
	st = ctrl.Status()
	if !st.FanEmergency || st.Phase != PhaseEmergency || st.FanAppliedPct != 100 || mock.FanTargetPct != 100 {
		t.Fatalf("expected GPU emergency 100%% fan & PhaseEmergency, got phase=%s emerg=%v fan=%.1f mockFan=%.1f",
			st.Phase, st.FanEmergency, st.FanAppliedPct, mock.FanTargetPct)
	}

	// 4. Bogus GPU temp (> 115C sanity cutoff) is ignored, falling back to cool CPU 42C
	gb.gpuTempC = 199.0
	ctrl.Step(now.Add(13 * time.Second))
	st = ctrl.Status()
	if st.FanEmergency || st.Phase == PhaseEmergency {
		t.Fatalf("expected bogus >115C GPU reading to be ignored and emergency cleared at CPU 42C, got phase=%s emerg=%v",
			st.Phase, st.FanEmergency)
	}
}
