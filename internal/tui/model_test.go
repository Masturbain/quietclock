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

func TestTUIRenderAndProfileSwitch(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 53.0
	mock.ManualLoad = 22.0

	ctrl, err := controller.New(cfg, "", mock, "v1.0.0", false, true)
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
}
