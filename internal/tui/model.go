// Package tui is the interactive terminal dashboard and fan curve editor.
package tui

import (
	"time"

	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/ipc"
	tea "github.com/charmbracelet/bubbletea"
)

const pollInterval = 500 * time.Millisecond

type view int

const (
	viewDashboard view = iota
	viewEditor
)

type tickMsg time.Time

type statusMsg struct {
	status  controller.Status
	toast   string
	err     error
	isToast bool
	fetched bool // a periodic fetch, so its history is sized for this terminal
}

// Model is the Bubble Tea application model.
type Model struct {
	client       ipc.ControlClient
	status       controller.Status
	hasStatus    bool
	connErr      string
	view         view
	editor       editor
	width        int
	height       int
	toast        string
	toastIsError bool
	toastExpires time.Time
}

// NewModel builds the TUI around an IPC or in-process client.
func NewModel(client ipc.ControlClient) Model {
	return Model{client: client, width: 100, height: 32}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.fetchStatusCmd(), tickCmd())
}

func tickCmd() tea.Cmd {
	return tea.Tick(pollInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// historyPoints is how many graph columns (braille dots) the dashboard can draw.
func (m Model) historyPoints() int {
	if m.width == 0 {
		return 0
	}
	return (max(minWidth, m.width) - 9) * 2
}

func (m Model) fetchStatusCmd() tea.Cmd {
	return func() tea.Msg {
		st, err := m.client.GetStatusSized(m.historyPoints())
		return statusMsg{status: st, err: err, fetched: true}
	}
}

// action runs a daemon command and reports its result as a toast.
func action(run func() (controller.Status, string, error)) tea.Cmd {
	return func() tea.Msg {
		st, msg, err := run()
		return statusMsg{status: st, toast: msg, err: err, isToast: true}
	}
}

func (m *Model) showToast(text string, isError bool) {
	m.toast, m.toastIsError = text, isError
	m.toastExpires = time.Now().Add(4 * time.Second)
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, m.fetchStatusCmd() // resize the graph's history right away
	case tickMsg:
		if time.Now().After(m.toastExpires) {
			m.toast = ""
		}
		return m, tea.Batch(m.fetchStatusCmd(), tickCmd())
	case statusMsg:
		if msg.err != nil {
			if msg.isToast {
				m.showToast(msg.err.Error(), true)
			} else {
				m.connErr, m.hasStatus = msg.err.Error(), false
			}
			return m, nil
		}
		if !msg.fetched && m.hasStatus {
			// Action replies carry default-resolution history; keep the one sized for the graph.
			msg.status.History, msg.status.HistoryWindowSec = m.status.History, m.status.HistoryWindowSec
		}
		m.status, m.hasStatus, m.connErr = msg.status, true, ""
		if msg.toast != "" {
			m.showToast(msg.toast, false)
		}
	case fanSavedMsg:
		return m.fanApplied(msg)
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" || key == "q" {
		return m, tea.Quit
	}
	if !m.hasStatus {
		return m, nil
	}
	if m.view == viewEditor {
		return m.handleEditorKey(key)
	}

	order := m.status.ProfileOrder
	switch key {
	case "tab", "c":
		return m.openEditor(), nil
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if i := int(key[0] - '1'); i < len(order) {
			name := order[i]
			return m, action(func() (controller.Status, string, error) { return m.client.SetProfile(name) })
		}
	case "left", "h", "right", "l":
		step := 1
		if key == "left" || key == "h" {
			step = -1
		}
		if len(order) > 0 {
			name := order[(indexOf(order, m.status.ActiveProfile)+step+len(order))%len(order)]
			return m, action(func() (controller.Status, string, error) { return m.client.SetProfile(name) })
		}
	case "+", "=":
		return m, m.tuneCmd(1, 0, 0)
	case "-", "_":
		return m, m.tuneCmd(-1, 0, 0)
	case "]":
		return m, m.tuneCmd(0, 3, 0)
	case "[":
		return m, m.tuneCmd(0, -3, 0)
	case ".", ">":
		return m, m.tuneCmd(0, 0, 5)
	case ",", "<":
		return m, m.tuneCmd(0, 0, -5)
	case "f":
		return m, action(m.client.CycleFanMode)
	case "p":
		paused := !m.status.Paused
		return m, action(func() (controller.Status, string, error) { return m.client.SetPaused(paused) })
	case "a":
		return m, action(m.client.ToggleAutoBattery)
	case "s":
		return m, action(m.client.SaveConfig)
	}
	return m, nil
}

func (m Model) tuneCmd(temp, cruise, fan float64) tea.Cmd {
	return action(func() (controller.Status, string, error) { return m.client.TuneProfile(temp, cruise, fan) })
}

func indexOf(list []string, v string) int {
	for i, s := range list {
		if s == v {
			return i
		}
	}
	return 0
}
