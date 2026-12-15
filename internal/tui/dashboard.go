package tui

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/charmbracelet/lipgloss"
)

const (
	minWidth = 72
)

// View renders the current screen.
func (m Model) View() string {
	w := max(minWidth, m.width)
	if !m.hasStatus {
		return m.renderConnecting(w)
	}
	if m.view == viewEditor {
		return m.renderEditor(w)
	}
	top := []string{m.renderHeader(w), m.renderTabs(w), m.renderTiles(w)}
	bottom := []string{m.renderPolicy(w), m.renderFooter(w, keyHints(
		"1-5", "profile", "tab", "fan curve", "f", "fan mode", "+/-", "temp", "[/]", "cpu", "p", "pause", "s", "save", "q", "quit"))}

	free := m.height - lipgloss.Height(strings.Join(append(top, bottom...), "\n"))
	cores := m.renderCores(w)
	// The history graph gets what is left; cores are dropped on short terminals.
	rows := free - lipgloss.Height(cores) - 2
	if rows < 5 {
		cores, rows = "", free-2
	}
	out := append(top, m.renderHistory(w, max(4, rows)))
	if cores != "" {
		out = append(out, cores)
	}
	return strings.Join(append(out, bottom...), "\n")
}

func (m Model) renderConnecting(w int) string {
	body := "Connecting to the quietclock daemon..."
	if m.connErr != "" {
		body = strings.Join([]string{
			fg(colorRed).Bold(true).Render("Unable to connect to quietclock daemon"),
			styleMuted.Render(m.connErr),
			"",
			"Start it:     " + styleKey.Render("sudo systemctl enable --now quietclock"),
			"Or preview:   " + styleKey.Render("quietclock --demo"),
			"",
			styleMuted.Render("Retrying... press q to quit."),
		}, "\n")
	}
	return panel("QUIETCLOCK", body, min(w, 84))
}

var cpuNoise = regexp.MustCompile(`\(R\)|\(TM\)|\(Simulated\)|CPU @.*|\d+th Gen `)

func (m Model) renderHeader(w int) string {
	st := m.status
	tel := st.Telemetry
	arch := fmt.Sprintf("%d threads", len(tel.Cores))
	if tel.IsHybrid {
		p, e := countCoreTypes(tel.Cores)
		arch = fmt.Sprintf("Hybrid %dP+%dE", p, e)
	}
	left := pill("QUIETCLOCK", colorAccent) + styleMuted.Render(" "+st.Version+"  ") +
		styleBold.Render(strings.Join(strings.Fields(cpuNoise.ReplaceAllString(tel.CPUModel, "")), " ")) +
		styleMuted.Render(" · "+arch)

	right := renderPhase(st) + " " + renderPower(tel.Power)
	if st.DemoMode {
		right += " " + pill("DEMO", colorPurple)
	} else if st.ReadOnly {
		right += " " + pill("READ-ONLY", colorYellow)
	}
	return spread(left, right, w)
}

func (m Model) renderTabs(w int) string {
	st := m.status
	editing := st.ActiveProfile
	if m.view == viewEditor {
		editing = m.editor.profile
	}
	var parts []string
	for i, name := range st.ProfileOrder {
		label := fmt.Sprintf("%d %s", i+1, name)
		switch {
		case name == editing:
			parts = append(parts, pill(label, colorGreen))
		case name == st.ActiveProfile:
			parts = append(parts, fg(colorGreen).Bold(true).Render(" "+label+"●"))
		default:
			parts = append(parts, styleMuted.Render(" "+label+" "))
		}
	}
	tab := func(label string, on bool) string {
		if on {
			return lipgloss.NewStyle().Bold(true).Underline(true).Foreground(colorAccent).Render(label)
		}
		return styleMuted.Render(label)
	}
	tabs := tab("Dashboard", m.view == viewDashboard) + "  " + tab("Fan curve", m.view == viewEditor)
	return spread(strings.Join(parts, " "), tabs, w)
}

// renderTiles shows the four numbers that matter, each with a bar.
func (m Model) renderTiles(w int) string {
	st := m.status
	tel := st.Telemetry
	prof := st.Profiles[st.ActiveProfile]
	tw := (w - 3) / 4
	last := w - 3 - 3*tw
	inner := tw - 4

	tile := func(title, value string, color lipgloss.Color, ratio float64, note string, width int) string {
		body := lipgloss.NewStyle().Bold(true).Foreground(color).Render(value) + "\n" +
			bar(ratio, width-4, color) + "\n" + styleMuted.Render(note)
		return panel(title, body, width)
	}

	tc := tempColor(tel.PackageTempC, prof.TargetTempC)
	temp := fmt.Sprintf("%.0f°C", tel.PackageTempC)
	note := fmt.Sprintf("target %.0f°C", prof.TargetTempC)
	if tel.GPUTempC > 0 && inner >= 20 {
		note += fmt.Sprintf(" · GPU %.0f°", tel.GPUTempC)
	}

	fanText, fanColor, fanRatio := formatFanKPI(st)

	load := fmt.Sprintf("%.0f%%", tel.TotalLoadPct)
	loadNote := fmt.Sprintf("cap %.0f/%.0f%%", st.PCoreCapPct, st.ECoreCapPct)
	if st.ThermalPenaltyPct >= 0.5 {
		loadNote = fmt.Sprintf("thermal trim -%.0f%%", st.ThermalPenaltyPct)
	}

	power, powerNote, powerRatio := "n/a", "RAPL unavailable", 0.0
	if tel.RAPL.Available {
		limit := tel.RAPL.MaxPL2W
		if limit <= 0 {
			limit = 55
		}
		power = fmt.Sprintf("%.1f W", tel.RAPL.PowerWatts)
		powerNote = fmt.Sprintf("limit %.0f/%.0f W", tel.RAPL.PL1Watts, tel.RAPL.PL2Watts)
		powerRatio = tel.RAPL.PowerWatts / limit
	}

	return lipgloss.JoinHorizontal(lipgloss.Top,
		tile("TEMP", temp, tc, tel.PackageTempC/100, note, tw), " ",
		tile("FAN", fanText, fanColor, fanRatio, fanNote(st), tw), " ",
		tile("LOAD", load, colorAccent, tel.TotalLoadPct/100, loadNote, tw), " ",
		tile("POWER", power, colorPurple, powerRatio, powerNote, last))
}

func fanNote(st controller.Status) string {
	prof := st.Profiles[st.ActiveProfile]
	switch {
	case st.FanEmergency:
		return "EMERGENCY 100%"
	case st.Paused:
		return "paused: BIOS auto"
	case !st.Telemetry.FanControl.DirectControl:
		return "firmware controlled"
	case prof.FanMode == config.FanModeAuto:
		return "BIOS auto"
	case prof.FanMode == config.FanModeFixed:
		return fmt.Sprintf("fixed %.0f%%", prof.FanFixedPct)
	case st.FanAppliedPct > st.FanTargetPct+3:
		return fmt.Sprintf("holding → %.0f%%", st.FanTargetPct)
	case st.FanTargetPct > st.FanAppliedPct+3:
		return fmt.Sprintf("rising → %.0f%%", st.FanTargetPct)
	default:
		return fmt.Sprintf("curve, max %.0f%%", prof.FanMaxPct)
	}
}

func formatFanKPI(st controller.Status) (string, lipgloss.Color, float64) {
	tel := st.Telemetry
	fc := tel.FanControl
	speedColor := func(pct float64) lipgloss.Color {
		switch {
		case pct <= 5:
			return colorGreen
		case pct < 45:
			return colorAccent
		case pct < 75:
			return colorYellow
		default:
			return colorRed
		}
	}

	if len(tel.Fans) > 0 {
		f := tel.Fans[0]
		pct := f.SpeedPct
		if pct < 0 && fc.DirectControl {
			pct = st.FanAppliedPct
		}
		switch {
		case f.RPM == 0:
			return "0 RPM (off)", colorGreen, 0
		case f.RPM > 0 && pct >= 0:
			return fmt.Sprintf("%d RPM %.0f%%", f.RPM, pct), speedColor(pct), pct / 100
		case f.RPM > 0:
			return fmt.Sprintf("%d RPM", f.RPM), colorAccent, float64(f.RPM) / 5000
		case pct >= 0 && pct <= 0.5:
			return "off", colorGreen, 0
		case pct >= 0:
			return fmt.Sprintf("%.0f%%", pct), speedColor(pct), pct / 100
		}
	}
	if fc.DirectControl {
		return fmt.Sprintf("%.0f%%", st.FanAppliedPct), speedColor(st.FanAppliedPct), st.FanAppliedPct / 100
	}
	if fc.PlatformProfileAvail {
		active := st.FanPlatformActive
		if active == "" {
			active = fc.PlatformProfile
		}
		if active == "" {
			active = "active"
		}
		return "EC: " + active, colorAccent, 0
	}
	return "N/A (run probe)", colorMuted, 0
}

// renderHistory plots temperature and fan duty on a shared 0-100 scale.
func (m Model) renderHistory(w, rows int) string {
	h := m.status.History
	plotW := w - 4 - 5
	c := newCanvas(plotW, rows)
	// The daemon sends one point per graph column; place each by its time so
	// the graph keeps a fixed scale and fills from the right as history grows.
	n := len(h)
	recent := h
	window := m.status.HistoryWindowSec
	if window <= 0 {
		window = float64(max(1, n))
	}
	x := func(i int) float64 { return 1 - h[n-1].Timestamp.Sub(h[i].Timestamp).Seconds()/window }
	for i := 1; i < n; i++ {
		c.line(x(i-1), recent[i-1].FanPct/100, x(i), recent[i].FanPct/100, colorAccent)
	}
	for i := 1; i < n; i++ {
		c.line(x(i-1), recent[i-1].TempC/100, x(i), recent[i].TempC/100, colorOrange)
	}

	lines := c.rows()
	for r := range lines {
		label := "    "
		switch r {
		case 0:
			label = "100 "
		case rows - 1:
			label = "  0 "
		case (rows - 1) / 2:
			label = " 50 "
		}
		lines[r] = styleMuted.Render(label+"│") + lines[r]
	}
	span := 0
	if n > 1 {
		span = int(h[n-1].Timestamp.Sub(h[0].Timestamp).Seconds() + 0.5)
	}
	title := fmt.Sprintf("HISTORY %ds  %s %s", span, fg(colorOrange).Render("━ temp °C"), fg(colorAccent).Render("━ fan %"))
	return panel(title, strings.Join(lines, "\n"), w)
}

func (m Model) renderCores(w int) string {
	cores := m.status.Telemetry.Cores
	if len(cores) == 0 {
		return panel("CORES", styleMuted.Render("No cpufreq cores detected."), w)
	}
	inner := w - 4
	cols := 2
	if inner >= 116 {
		cols = 4
	} else if inner >= 84 {
		cols = 3
	}
	colW := (inner - (cols-1)*3) / cols
	barW := max(6, colW-15)
	rows := (len(cores) + cols - 1) / cols

	var lines []string
	for r := 0; r < rows; r++ {
		var cells []string
		for c := 0; c < cols; c++ {
			i := c*rows + r
			if i >= len(cores) {
				break
			}
			core := cores[i]
			prefix, color := "C", colorAccent
			switch core.Type {
			case hardware.CoreP:
				prefix = "P"
			case hardware.CoreE:
				prefix, color = "E", colorGreen
			}
			cells = append(cells, fmt.Sprintf("%s %s %s %s",
				fg(color).Bold(true).Render(fmt.Sprintf("%s%02d", prefix, core.ID)),
				clockBar(core.CurFreqKHz, core.CapFreqKHz, core.MaxFreqKHz, barW, color),
				styleBold.Render(fmt.Sprintf("%.1fG", float64(core.CurFreqKHz)/1e6)),
				styleMuted.Render(fmt.Sprintf("%3.0f%%", core.LoadPct))))
		}
		lines = append(lines, strings.Join(cells, "   "))
	}
	return panel("CORES  "+styleMuted.Render("█ clock ▒ cap"), strings.Join(lines, "\n"), w)
}

// renderPolicy summarises the active profile in one line.
func (m Model) renderPolicy(w int) string {
	st := m.status
	p := st.Profiles[st.ActiveProfile]
	item := func(k, v string) string { return styleMuted.Render(k+" ") + styleBold.Render(v) }
	items := []string{
		item("CPU", fmt.Sprintf("%.0f→%.0f%%", p.PCoreCruisePct, p.PCoreBoostPct)),
		item("turbo", string(p.TurboMode)),
		item("epp", p.EPP),
	}
	if b := st.Telemetry.FanControl.Backend; b != "" {
		items = append(items, item("fan", b))
	}
	auto := "off"
	if st.AutoBatterySwitch {
		auto = "on"
	}
	items = append(items, item("auto-battery", auto))
	if st.LastError != "" {
		items = []string{fg(colorRed).Render("⚠ " + st.LastError)}
	}
	return spread(" "+strings.Join(items, styleMuted.Render("  ·  ")), "", w)
}

// renderFooter shows key hints, replaced on the right by the latest message.
func (m Model) renderFooter(w int, keys string) string {
	if m.toast == "" {
		return spread(" "+keys, "", w)
	}
	msg := fg(colorGreen).Bold(true).Render("✓ " + m.toast)
	if m.toastIsError {
		msg = fg(colorRed).Bold(true).Render("✗ " + m.toast)
	}
	return spread("", msg, w)
}

func renderPhase(st controller.Status) string {
	switch st.Phase {
	case controller.PhaseCruise:
		return pill("● CRUISE", colorGreen)
	case controller.PhaseArming:
		delay := st.Profiles[st.ActiveProfile].BoostDelayMS
		return pill(fmt.Sprintf("◐ ARMING %.1fs/%.1fs", float64(st.SustainedLoadMS)/1000, float64(delay)/1000), colorYellow)
	case controller.PhaseBoost:
		return pill("▲ BOOST", colorAccent)
	case controller.PhaseThermal:
		return pill("◆ THERMAL GUARD", colorOrange)
	case controller.PhaseEmergency:
		return pill("▲ EMERGENCY", colorRed)
	case controller.PhasePaused:
		return pill("⏸ PAUSED", colorMuted)
	default:
		return pill(string(st.Phase), colorMuted)
	}
}

func renderPower(p hardware.PowerInfo) string {
	if !p.HasBattery {
		return styleMuted.Render("⚡ AC")
	}
	if p.OnAC {
		return fg(colorGreen).Render(fmt.Sprintf("⚡ AC %d%%", p.BatteryPct))
	}
	c := colorYellow
	if p.BatteryPct <= 20 {
		c = colorRed
	}
	return fg(c).Render(fmt.Sprintf("BAT %d%%", p.BatteryPct))
}

func tempColor(cur, target float64) lipgloss.Color {
	switch {
	case cur >= target+3:
		return colorRed
	case cur >= target-3:
		return colorOrange
	case cur >= target-10:
		return colorYellow
	default:
		return colorGreen
	}
}

func countCoreTypes(cores []hardware.CoreInfo) (p, e int) {
	for _, c := range cores {
		switch c.Type {
		case hardware.CoreP:
			p++
		case hardware.CoreE:
			e++
		}
	}
	return p, e
}
