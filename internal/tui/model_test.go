package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/Masturbain/quietclock/internal/ipc"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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
	if !strings.Contains(view, "HISTORY") {
		t.Fatalf("expected history panel in view")
	}
	if !strings.Contains(view, "FAN") || !strings.Contains(view, "TEMP") {
		t.Fatalf("expected FAN and TEMP tiles in view")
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
	if m.status.ActiveProfile != "silent" {
		t.Fatalf("expected silent active")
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
	if txt != "40%" {
		t.Fatalf("expected '40%%', got %q", txt)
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
	if txt != "2100 RPM 35%" {
		t.Fatalf("expected '2100 RPM 35%%', got %q", txt)
	}

	// 4. Hidden/unavailable
	stNone := controller.Status{}
	txt, _, _ = formatFanKPI(stNone)
	if txt != "N/A (run probe)" {
		t.Fatalf("expected 'N/A (run probe)', got %q", txt)
	}
}

// press sends keys and runs every command they produce, like the Bubble Tea loop.
func press(t *testing.T, m Model, keys ...string) Model {
	t.Helper()
	types := map[string]tea.KeyType{"tab": tea.KeyTab, "esc": tea.KeyEsc, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight}
	for _, k := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		if typ, ok := types[k]; ok {
			msg = tea.KeyMsg{Type: typ}
		}
		updated, cmd := m.Update(msg)
		m = updated.(Model)
		for cmd != nil {
			updated, cmd = m.Update(cmd())
			m = updated.(Model)
		}
	}
	return m
}

func newTestModel(t *testing.T) (Model, *controller.Controller) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.StatePath = ""
	ctrl, err := controller.New(cfg, "", hardware.NewMockBackend(false), "test", false, true)
	if err != nil {
		t.Fatal(err)
	}
	ctrl.Step(time.Now())
	m := NewModel(ipc.NewLocalClient(ctrl))
	updated, _ := m.Update(m.fetchStatusCmd()())
	return updated.(Model), ctrl
}

func TestCurveEditorAppliesChangesLive(t *testing.T) {
	m, ctrl := newTestModel(t)
	curve := func() []config.FanCurvePoint { return ctrl.Status().Profiles["quiet"].FanCurve }
	before := curve()

	m = press(t, m, "tab", "right", "right", "up", "up", ".")
	after := curve()
	if after[2].SpeedPct != before[2].SpeedPct+2 || after[2].TempC != before[2].TempC+1 {
		t.Fatalf("point 3 not moved: %v -> %v", before[2], after[2])
	}
	if !m.editor.unsaved || !strings.Contains(m.View(), "not saved") {
		t.Fatal("editor should report unsaved changes")
	}

	// Lowering a point below its neighbour drags the earlier points down.
	for i := 0; i < 40; i++ {
		m = press(t, m, "down")
	}
	pts := curve()
	for i := 1; i < len(pts); i++ {
		if pts[i].SpeedPct < pts[i-1].SpeedPct {
			t.Fatalf("curve must never fall: %v", pts)
		}
	}

	n := len(pts)
	m = press(t, m, "n")
	if len(curve()) != n+1 {
		t.Fatalf("expected a new point, got %v", curve())
	}
	m = press(t, m, "x", "o", "right", "r")
	if fmt.Sprint(curve()) != fmt.Sprint(config.DefaultFanSettings("quiet").Curve) {
		t.Fatalf("reset should restore the default curve, got %v", curve())
	}
	m = press(t, m, "esc")
	if m.view != viewDashboard {
		t.Fatal("esc should return to the dashboard")
	}
}

func TestViewsFitTheTerminal(t *testing.T) {
	m, _ := newTestModel(t)
	for _, size := range [][2]int{{80, 24}, {100, 30}, {120, 40}, {160, 50}, {220, 60}} {
		updated, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = updated.(Model)
		for name, v := range map[string]string{"dashboard": m.View(), "editor": press(t, m, "tab").View()} {
			if h := lipgloss.Height(v); h > size[1] {
				t.Errorf("%s at %dx%d is %d lines tall", name, size[0], size[1], h)
			}
			if w := lipgloss.Width(v); w > size[0] {
				t.Errorf("%s at %dx%d is %d columns wide", name, size[0], size[1], w)
			}
			if size[0] >= 120 {
				// Big terminals are used in full, not left in a corner.
				if w := lipgloss.Width(v); w != size[0] {
					t.Errorf("%s at %dx%d only uses %d columns", name, size[0], size[1], w)
				}
				if h := lipgloss.Height(v); h < size[1]-1 {
					t.Errorf("%s at %dx%d only uses %d lines", name, size[0], size[1], h)
				}
			}
		}
	}
}

func TestHistoryUsesOnePointPerColumn(t *testing.T) {
	m, ctrl := newTestModel(t)
	for _, width := range []int{80, 160, 240} {
		updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 50})
		m = updated.(Model)
		want := m.historyPoints()
		if want != (width-9)*2 {
			t.Fatalf("width %d asks for %d points", width, want)
		}
		st, err := m.client.GetStatusSized(want)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.History) > want {
			t.Fatalf("width %d got %d points for %d columns", width, len(st.History), want)
		}
	}
	_ = ctrl

	// Fill a wide graph with a full window of 0.5 s samples: it must reach both edges.
	m.status.HistoryWindowSec = 240
	m.status.History = nil
	end := time.Now()
	for i := 0; i < 462; i++ {
		ts := end.Add(-time.Duration(461-i) * 520 * time.Millisecond)
		m.status.History = append(m.status.History, controller.HistoryPoint{Timestamp: ts, TempC: 40 + float64(i%20), FanPct: 30})
	}
	leftmost := 1 << 30
	for _, line := range strings.Split(m.renderHistory(240, 20), "\n")[1:19] {
		runes := []rune(line)
		for i := 7; i < len(runes); i++ { // skip border and axis labels
			if r := runes[i]; r >= 0x2801 && r <= 0x28ff {
				leftmost = min(leftmost, i)
				break
			}
		}
	}
	if leftmost > 12 {
		t.Fatalf("a full window should reach the left edge, starts at column %d", leftmost)
	}
}
