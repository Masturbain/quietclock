package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// TestRenderScreenshots writes the TUI's colored output for a recorded status,
// which scripts/screenshots.sh turns into the README images. It is skipped
// unless QUIETCLOCK_STATUS and QUIETCLOCK_SHOTS are set.
func TestRenderScreenshots(t *testing.T) {
	statusPath, outDir := os.Getenv("QUIETCLOCK_STATUS"), os.Getenv("QUIETCLOCK_SHOTS")
	if statusPath == "" || outDir == "" {
		t.Skip("set QUIETCLOCK_STATUS and QUIETCLOCK_SHOTS to render screenshots")
	}
	data, err := os.ReadFile(statusPath)
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(nil)
	if err := json.Unmarshal(data, &m.status); err != nil {
		t.Fatal(err)
	}
	m.hasStatus = true
	lipgloss.SetColorProfile(termenv.ANSI256)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 108, Height: 34})
	m = updated.(Model)

	editor := m.openEditor()
	editor.editor.point = 2
	for name, view := range map[string]string{"dashboard": m.View(), "fan-curve": editor.View()} {
		if err := os.WriteFile(filepath.Join(outDir, name+".ans"), []byte(view), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
