package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/Masturbain/quietclock/internal/ipc"
	tea "github.com/charmbracelet/bubbletea"
)

func TestTUIRenderAndProfileAndFanControls(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 53.0
	mock.ManualLoad = 22.0

	ctrl, err := controller.New(cfg, "", mock, "v1.1.0", false, true)
	if err != nil {
		t.Fatal(err)
	}
	ctrl.Step(time.Now())

	client := ipc.NewLocalClient(ctrl)
	m := NewModel(client)

	// Simulate initial status fetch
	msg := m.fetchStatusCmd()()
	updated, _ := m.Update(msg)
	m = updated.(Model)

	view := m.View()
	if !strings.Contains(view, "QUIETCLOCK") {
		t.Fatalf("expected QUIETCLOCK banner in view")
	}
	if !strings.Contains(view, "Hybrid 8P+8E") {
		t.Fatalf("expected Hybrid 8P+8E badge in view")
	}
	if !strings.Contains(view, "ACTIVE POLICY: QUIET") {
		t.Fatalf("expected active policy QUIET in view")
	}
	if !strings.Contains(view, "Fan Control:") || !strings.Contains(view, "Fan %") {
		t.Fatalf("expected Fan Control line and Fan %% sparkline in view")
	}

	// Press '1' to switch to silent profile
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("expected command when pressing '1'")
	}
	updated, _ = m.Update(cmd())
	m = updated.(Model)
	if m.status.ActiveProfile != "silent" {
		t.Fatalf("expected profile silent after pressing '1', got %q", m.status.ActiveProfile)
	}
	if !strings.Contains(m.View(), "ACTIVE POLICY: SILENT") {
		t.Fatalf("expected ACTIVE POLICY: SILENT in view")
	}

	// Press 'f' to cycle fan mode from curve -> fixed
	updated, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	m = updated.(Model)
	updated, _ = m.Update(cmd())
	m = updated.(Model)
	if m.status.FanMode != config.FanModeFixed {
		t.Fatalf("expected fan mode fixed after pressing 'f', got %s", m.status.FanMode)
	}

	// Press '.' to increase fixed fan % by +5
	before := m.status.Profiles["silent"].FanFixedPct
	updated, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'.'}})
	m = updated.(Model)
	updated, _ = m.Update(cmd())
	m = updated.(Model)
	if m.status.Profiles["silent"].FanFixedPct != before+5 {
		t.Fatalf("expected fixed fan pct %.0f, got %.0f", before+5, m.status.Profiles["silent"].FanFixedPct)
	}
}

func TestFormatFanKPIVariants(t *testing.T) {
	// 1. Policy-only fallback (no hwmon fans, platform_profile available)
	stPolicy := controller.Status{
		Telemetry: hardware.Telemetry{
			FanControl: hardware.FanControlInfo{
				Backend:              "platform",
				DirectControl:        false,
				PlatformProfileAvail: true,
				PlatformProfile:      "quiet",
			},
		},
	}
	txt, _, _ := formatFanKPI(stPolicy)
	if txt != "EC: quiet" {
		t.Fatalf("expected 'EC: quiet', got %q", txt)
	}

	// 2. Duty % only (e.g. ACPI cooling_device without RPM tach)
	stDuty := controller.Status{
		Telemetry: hardware.Telemetry{
			Fans: []hardware.FanReading{{Name: "Fan", Source: "acpi", RPM: -1, SpeedPct: 40}},
			FanControl: hardware.FanControlInfo{
				Backend:       "acpi",
				DirectControl: true,
			},
		},
	}
	txt, _, _ = formatFanKPI(stDuty)
	if txt != "40% (acpi)" {
		t.Fatalf("expected '40%% (acpi)', got %q", txt)
	}

	// 3. RPM + Duty %
	stRPM := controller.Status{
		Telemetry: hardware.Telemetry{
			Fans: []hardware.FanReading{{Name: "CPU Fan", Source: "hwmon", RPM: 2100, SpeedPct: 35}},
			FanControl: hardware.FanControlInfo{
				Backend:       "hwmon",
				DirectControl: true,
			},
		},
	}
	txt, _, _ = formatFanKPI(stRPM)
	if txt != "2100 RPM (35%)" {
		t.Fatalf("expected '2100 RPM (35%%)', got %q", txt)
	}

	// 4. Hidden/unavailable
	stNone := controller.Status{}
	txt, _, _ = formatFanKPI(stNone)
	if txt != "N/A (run probe)" {
		t.Fatalf("expected 'N/A (run probe)', got %q", txt)
	}
}
