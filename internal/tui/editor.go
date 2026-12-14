package tui

import (
	"fmt"
	"math"
	"strings"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	tea "github.com/charmbracelet/bubbletea"
)

// Temperature range shown by the curve editor.
const (
	plotMinC = 30.0
	plotMaxC = 100.0
)

// editor holds the fan curve being edited. Every change is applied to the
// daemon immediately; "s" writes it to disk.
type editor struct {
	profile  string
	draft    config.FanSettings
	point    int
	field    int
	onFields bool // arrows edit the response settings instead of the curve
	dirty    bool // draft changed since the last send
	inflight bool // a send is waiting for its reply
	unsaved  bool
	save     bool // save once the pending change has landed
}

// fanSavedMsg is the daemon's reply to an applied or reset curve.
type fanSavedMsg struct {
	status controller.Status
	toast  string
	err    error
	reload bool
}

type field struct {
	label, unit    string
	step, min, max float64
	value          func(*config.FanSettings) *float64
}

var fields = []field{
	{"smoothing", "s", 1, 1, 60, func(s *config.FanSettings) *float64 { return &s.SmoothingSec }},
	{"hold", "s", 1, 0, 180, func(s *config.FanSettings) *float64 { return &s.HoldSec }},
	{"ramp up", "%/s", 1, 1, 100, func(s *config.FanSettings) *float64 { return &s.RampUpPctPerSec }},
	{"ramp down", "%/s", 0.5, 0.5, 100, func(s *config.FanSettings) *float64 { return &s.RampDownPctPerSec }},
	{"max fan", "%", 5, 0, 100, func(s *config.FanSettings) *float64 { return &s.MaxPct }},
}

func (m Model) openEditor() Model {
	m.view = viewEditor
	m.editor = editor{profile: m.status.ActiveProfile, draft: m.status.Profiles[m.status.ActiveProfile].FanSettings()}
	return m
}

func (m Model) handleEditorKey(key string) (tea.Model, tea.Cmd) {
	e := &m.editor
	switch key {
	case "esc", "tab", "c":
		m.view = viewDashboard
		return m, nil
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if i := int(key[0] - '1'); i < len(m.status.ProfileOrder) && !e.inflight {
			name := m.status.ProfileOrder[i]
			unsaved := e.unsaved
			m.editor = editor{profile: name, draft: m.status.Profiles[name].FanSettings(), unsaved: unsaved}
		}
		return m, nil
	case "o", "enter":
		e.onFields = !e.onFields
		return m, nil
	case "s":
		if e.inflight {
			e.save = true
			return m, nil
		}
		e.unsaved = false
		return m, action(m.client.SaveConfig)
	case "r":
		if e.inflight {
			return m, nil
		}
		e.inflight, e.unsaved = true, true
		name, client := e.profile, m.client
		return m, func() tea.Msg {
			st, toast, err := client.ResetFanSettings(name)
			return fanSavedMsg{status: st, toast: toast, err: err, reload: true}
		}
	case "f":
		return m, action(m.client.CycleFanMode)
	}

	before := e.draft
	before.Curve = append([]config.FanCurvePoint(nil), e.draft.Curve...)
	if e.onFields {
		e.editField(key)
	} else {
		e.editCurve(key)
	}
	if fmt.Sprint(before) == fmt.Sprint(e.draft) {
		return m, nil
	}
	e.dirty, e.unsaved = true, true
	return m.sendDraft()
}

func (e *editor) editField(key string) {
	switch key {
	case "up", "k":
		e.field = (e.field + len(fields) - 1) % len(fields)
	case "down", "j":
		e.field = (e.field + 1) % len(fields)
	case "left", "h", "right", "l", "+", "-", "=":
		f := fields[e.field]
		step := f.step
		if key == "left" || key == "h" || key == "-" {
			step = -step
		}
		v := f.value(&e.draft)
		*v = math.Min(f.max, math.Max(f.min, *v+step))
	}
}

func (e *editor) editCurve(key string) {
	pts := e.draft.Curve
	if len(pts) == 0 {
		return
	}
	e.point = min(e.point, len(pts)-1)
	switch key {
	case "left", "h":
		e.point = max(0, e.point-1)
	case "right", "l":
		e.point = min(len(pts)-1, e.point+1)
	case "up", "k":
		e.setSpeed(pts[e.point].SpeedPct + 1)
	case "down", "j":
		e.setSpeed(pts[e.point].SpeedPct - 1)
	case "shift+up", "K", "pgup":
		e.setSpeed(pts[e.point].SpeedPct + 5)
	case "shift+down", "J", "pgdown":
		e.setSpeed(pts[e.point].SpeedPct - 5)
	case "shift+left", "H", ",":
		e.setTemp(pts[e.point].TempC - 1)
	case "shift+right", "L", ".":
		e.setTemp(pts[e.point].TempC + 1)
	case "n", "a":
		e.addPoint()
	case "x", "d", "delete":
		if len(pts) > config.MinCurvePoints {
			e.draft.Curve = append(pts[:e.point:e.point], pts[e.point+1:]...)
			e.point = min(e.point, len(e.draft.Curve)-1)
		}
	}
}

// setSpeed moves the selected point, dragging neighbours along so the curve
// never goes down as the temperature goes up.
func (e *editor) setSpeed(pct float64) {
	pct = math.Min(100, math.Max(0, pct))
	pts := e.draft.Curve
	pts[e.point].SpeedPct = pct
	for i := range pts {
		if i < e.point {
			pts[i].SpeedPct = math.Min(pts[i].SpeedPct, pct)
		} else {
			pts[i].SpeedPct = math.Max(pts[i].SpeedPct, pct)
		}
	}
	// Raising a point above the cap means the user wants the cap raised too.
	e.draft.MaxPct = math.Max(e.draft.MaxPct, pct)
}

func (e *editor) setTemp(temp float64) {
	pts := e.draft.Curve
	lo, hi := plotMinC, plotMaxC
	if e.point > 0 {
		lo = pts[e.point-1].TempC + 1
	}
	if e.point < len(pts)-1 {
		hi = pts[e.point+1].TempC - 1
	}
	if lo <= hi {
		pts[e.point].TempC = math.Min(hi, math.Max(lo, temp))
	}
}

// addPoint inserts a point halfway to the next one (or past the last).
func (e *editor) addPoint() {
	pts := e.draft.Curve
	if len(pts) >= config.MaxCurvePoints {
		return
	}
	a := pts[e.point]
	p := config.FanCurvePoint{TempC: a.TempC + 6, SpeedPct: math.Min(100, a.SpeedPct+10)}
	if e.point < len(pts)-1 {
		b := pts[e.point+1]
		if b.TempC-a.TempC < 2 {
			return
		}
		p = config.FanCurvePoint{TempC: math.Round((a.TempC + b.TempC) / 2), SpeedPct: math.Round((a.SpeedPct + b.SpeedPct) / 2)}
	}
	if p.TempC > plotMaxC {
		return
	}
	out := append(pts[:e.point+1:e.point+1], p)
	e.draft.Curve = append(out, pts[e.point+1:]...)
	e.point++
}

// sendDraft applies the draft unless a send is already in flight, so that
// replies can never arrive out of order.
func (m Model) sendDraft() (tea.Model, tea.Cmd) {
	e := &m.editor
	if e.inflight || !e.dirty {
		return m, nil
	}
	e.inflight, e.dirty = true, false
	name, client := e.profile, m.client
	draft := e.draft
	draft.Curve = append([]config.FanCurvePoint(nil), e.draft.Curve...)
	return m, func() tea.Msg {
		st, _, err := client.SetFanSettings(name, draft)
		return fanSavedMsg{status: st, err: err}
	}
}

func (m Model) fanApplied(msg fanSavedMsg) (tea.Model, tea.Cmd) {
	e := &m.editor
	e.inflight = false
	if msg.err != nil {
		e.save = false
		m.showToast(msg.err.Error(), true)
		e.draft = m.status.Profiles[e.profile].FanSettings()
		return m, nil
	}
	m.status = msg.status
	if msg.reload {
		e.draft = m.status.Profiles[e.profile].FanSettings()
		e.point = 0
	}
	if msg.toast != "" {
		m.showToast(msg.toast, false)
	}
	if e.dirty {
		return m.sendDraft()
	}
	if e.save {
		e.save, e.unsaved = false, false
		return m, action(m.client.SaveConfig)
	}
	return m, nil
}

func (m Model) renderEditor(w int) string {
	e := m.editor
	st := m.status
	top := []string{m.renderHeader(w), m.renderTabs(w)}

	// Response settings.
	var settings []string
	for i, f := range fields {
		text := fmt.Sprintf("%s %g%s", f.label, *f.value(&e.draft), f.unit)
		switch {
		case e.onFields && i == e.field:
			settings = append(settings, pill(text, colorYellow))
		default:
			settings = append(settings, styleMuted.Render(f.label+" ")+styleBold.Render(fmt.Sprintf("%g%s", *f.value(&e.draft), f.unit)))
		}
	}

	selected := ""
	if e.point < len(e.draft.Curve) {
		p := e.draft.Curve[e.point]
		selected = fmt.Sprintf("point %d/%d   %s → %s", e.point+1, len(e.draft.Curve),
			fg(colorYellow).Bold(true).Render(fmt.Sprintf("%.0f°C", p.TempC)),
			fg(colorYellow).Bold(true).Render(fmt.Sprintf("%.0f%% fan", p.SpeedPct)))
	}
	state := fg(colorGreen).Render("saved")
	if e.unsaved {
		state = fg(colorYellow).Render("live, not saved (s)")
	}
	if mode := st.Profiles[e.profile].FanMode; mode != config.FanModeCurve {
		state = fg(colorRed).Render(fmt.Sprintf("fan mode is %q: curve unused", mode))
	}
	info := panel("RESPONSE", spread(selected, state, w-4)+"\n"+strings.Join(settings, "   "), w)

	var keys string
	if e.onFields {
		keys = keyHints("↑↓", "setting", "←→", "change", "o", "back to curve", "r", "reset", "s", "save", "esc", "dashboard")
	} else {
		keys = keyHints("←→", "point", "↑↓", "speed", ", .", "temp", "n/x", "add/del", "o", "response", "r", "reset", "s", "save", "esc", "back")
	}
	footer := m.renderFooter(w, keys)

	used := len(top) + strings.Count(info, "\n") + 1 + 1
	rows := min(22, max(8, m.height-used-4)) // panel borders + axis + legend
	return strings.Join(append(top, m.renderCurve(w, rows), info, footer), "\n")
}

func (m Model) renderCurve(w, rows int) string {
	e := m.editor
	st := m.status
	plotW := w - 4 - 5
	c := newCanvas(plotW, rows)
	x := func(temp float64) float64 { return (temp - plotMinC) / (plotMaxC - plotMinC) }
	capped := func(pct float64) float64 { return math.Min(pct, e.draft.MaxPct) / 100 }

	pts := e.draft.Curve
	if n := len(pts); n > 0 {
		c.line(x(plotMinC), capped(pts[0].SpeedPct), x(pts[0].TempC), capped(pts[0].SpeedPct), colorAccent)
		for i := 1; i < n; i++ {
			a, b := pts[i-1], pts[i]
			// Sample each segment so the max-fan cap shows where it bites.
			for s := 0.0; s < 20; s++ {
				at := func(t float64) (float64, float64) {
					return a.TempC + t*(b.TempC-a.TempC), a.SpeedPct + t*(b.SpeedPct-a.SpeedPct)
				}
				t0, p0 := at(s / 20)
				t1, p1 := at((s + 1) / 20)
				c.line(x(t0), capped(p0), x(t1), capped(p1), colorAccent)
			}
		}
		c.line(x(pts[n-1].TempC), capped(pts[n-1].SpeedPct), x(plotMaxC), capped(pts[n-1].SpeedPct), colorAccent)
	}
	for i, p := range pts {
		col, row := c.cell(x(p.TempC), p.SpeedPct/100)
		if i == e.point && !e.onFields {
			c.stamp(col, row, '◆', colorYellow)
		} else {
			c.stamp(col, row, '●', colorText)
		}
	}

	// Where the machine is right now, if this is the running profile.
	live := e.profile == st.ActiveProfile && st.FanTempC > 0
	if live {
		col, row := c.cell(x(st.FanTempC), st.FanAppliedPct/100)
		c.stamp(col, row, '✚', colorGreen)
		c.guide(x(st.FanTempC), '┊', colorGreen)
	}
	c.guide(x(st.FanConfig.CriticalTempC), '┊', colorRed)

	lines := c.rows()
	for r := range lines {
		label := "    "
		for _, pct := range []float64{0, 25, 50, 75, 100} {
			if _, row := c.cell(0, pct/100); row == r {
				label = fmt.Sprintf("%3.0f%%", pct)
			}
		}
		lines[r] = styleMuted.Render(label+"│") + lines[r]
	}

	axis := []rune(strings.Repeat(" ", plotW))
	for temp := plotMinC; temp <= plotMaxC; temp += 10 {
		col, _ := c.cell(x(temp), 0)
		label := []rune(fmt.Sprintf("%.0f°", temp))
		start := max(0, min(plotW-len(label), col-1))
		copy(axis[start:], label)
	}
	legend := fg(colorRed).Render("┊ critical")
	if live {
		legend = fg(colorGreen).Render(fmt.Sprintf("✚ now %.0f°C %.0f%%", st.FanTempC, st.FanAppliedPct)) + "   " + legend
	}
	lines = append(lines, "     "+styleMuted.Render(string(axis)))
	lines = append(lines, "     "+legend)
	return panel("FAN CURVE · "+strings.ToUpper(e.profile), strings.Join(lines, "\n"), w)
}
