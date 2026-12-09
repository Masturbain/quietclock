package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/Masturbain/quietclock/internal/ipc"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const pollInterval = 350 * time.Millisecond

var (
	colorAccent  = lipgloss.Color("81")  // Cyan
	colorGreen   = lipgloss.Color("78")  // Mint green
	colorYellow  = lipgloss.Color("221") // Warm amber
	colorOrange  = lipgloss.Color("209") // Thermal orange
	colorRed     = lipgloss.Color("203") // Coral red
	colorPurple  = lipgloss.Color("141") // Soft violet
	colorMuted   = lipgloss.Color("244")
	colorDim     = lipgloss.Color("239")
	colorBorder  = lipgloss.Color("240")
	colorPanelBG = lipgloss.Color("235")

	styleTitle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("16")).
			Background(colorAccent).
			Padding(0, 1)

	styleSectionHeader = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorAccent)

	styleMuted = lipgloss.NewStyle().Foreground(colorMuted)
	styleBold  = lipgloss.NewStyle().Bold(true)

	styleBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorder).
			Padding(0, 1)

	styleKey = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)
)

type tickMsg time.Time

type statusMsg struct {
	status  controller.Status
	toast   string
	err     error
	isToast bool
}

// Model is the Bubble Tea application model for the quietclock dashboard.
type Model struct {
	client       ipc.ControlClient
	status       controller.Status
	hasStatus    bool
	connErr      string
	cursor       int
	width        int
	height       int
	toast        string
	toastExpires time.Time
}

// NewModel initializes the TUI model with an IPC or local ControlClient.
func NewModel(client ipc.ControlClient) Model {
	return Model{
		client: client,
		width:  104,
		height: 30,
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.fetchStatusCmd(), tickCmd())
}

func tickCmd() tea.Cmd {
	return tea.Tick(pollInterval, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m Model) fetchStatusCmd() tea.Cmd {
	return func() tea.Msg {
		st, err := m.client.GetStatus()
		return statusMsg{status: st, err: err}
	}
}

func (m Model) setProfileCmd(name string) tea.Cmd {
	return func() tea.Msg {
		st, msg, err := m.client.SetProfile(name)
		return statusMsg{status: st, toast: msg, err: err, isToast: true}
	}
}

func (m Model) tuneCmd(tempDelta, cruiseDelta, fanDelta float64) tea.Cmd {
	return func() tea.Msg {
		st, msg, err := m.client.TuneProfile(tempDelta, cruiseDelta, fanDelta)
		return statusMsg{status: st, toast: msg, err: err, isToast: true}
	}
}

func (m Model) cycleFanModeCmd() tea.Cmd {
	return func() tea.Msg {
		st, msg, err := m.client.CycleFanMode()
		return statusMsg{status: st, toast: msg, err: err, isToast: true}
	}
}

func (m Model) togglePauseCmd(paused bool) tea.Cmd {
	return func() tea.Msg {
		st, msg, err := m.client.SetPaused(paused)
		return statusMsg{status: st, toast: msg, err: err, isToast: true}
	}
}

func (m Model) toggleAutoBatCmd() tea.Cmd {
	return func() tea.Msg {
		st, msg, err := m.client.ToggleAutoBattery()
		return statusMsg{status: st, toast: msg, err: err, isToast: true}
	}
}

func (m Model) saveConfigCmd() tea.Cmd {
	return func() tea.Msg {
		st, msg, err := m.client.SaveConfig()
		return statusMsg{status: st, toast: msg, err: err, isToast: true}
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tickMsg:
		if !m.toastExpires.IsZero() && time.Now().After(m.toastExpires) {
			m.toast = ""
			m.toastExpires = time.Time{}
		}
		return m, tea.Batch(m.fetchStatusCmd(), tickCmd())

	case statusMsg:
		if msg.err != nil {
			if msg.isToast {
				m.toast = "Error: " + msg.err.Error()
				m.toastExpires = time.Now().Add(4 * time.Second)
			} else {
				m.connErr = msg.err.Error()
			}
			return m, nil
		}
		wasInit := m.hasStatus
		m.status = msg.status
		m.hasStatus = true
		m.connErr = ""
		if !wasInit {
			for i, name := range m.status.ProfileOrder {
				if name == m.status.ActiveProfile {
					m.cursor = i
					break
				}
			}
		}
		if msg.toast != "" {
			m.toast = msg.toast
			m.toastExpires = time.Now().Add(3 * time.Second)
		}
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			if len(m.status.ProfileOrder) > 0 && m.cursor > 0 {
				m.cursor--
			}
			return m, nil
		case "down", "j":
			if m.cursor < len(m.status.ProfileOrder)-1 {
				m.cursor++
			}
			return m, nil
		case "enter", " ":
			if m.cursor >= 0 && m.cursor < len(m.status.ProfileOrder) {
				return m, m.setProfileCmd(m.status.ProfileOrder[m.cursor])
			}
		case "1", "2", "3", "4", "5", "6", "7", "8", "9":
			idx := int(msg.String()[0] - '1')
			if idx >= 0 && idx < len(m.status.ProfileOrder) {
				m.cursor = idx
				return m, m.setProfileCmd(m.status.ProfileOrder[idx])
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
			return m, m.cycleFanModeCmd()
		case "p":
			return m, m.togglePauseCmd(!m.status.Paused)
		case "a":
			return m, m.toggleAutoBatCmd()
		case "s":
			return m, m.saveConfigCmd()
		}
	}
	return m, nil
}

func (m Model) View() string {
	w := m.width
	if w < 72 {
		w = 72
	}

	if !m.hasStatus {
		return m.renderConnecting(w)
	}

	header := m.renderHeader(w)
	upper := m.renderUpperSection(w)
	cores := m.renderCoresPanel(w)
	footer := m.renderFooter(w)

	return lipgloss.JoinVertical(lipgloss.Left, header, upper, cores, footer)
}

func (m Model) renderConnecting(w int) string {
	var body strings.Builder
	body.WriteString(styleTitle.Render(" QUIETCLOCK "))
	body.WriteString("\n\n")
	if m.connErr != "" {
		body.WriteString(lipgloss.NewStyle().Foreground(colorRed).Bold(true).Render("Unable to connect to quietclock daemon"))
		body.WriteString("\n")
		body.WriteString(styleMuted.Render("Error: "+m.connErr) + "\n\n")
		body.WriteString("Start and enable the systemd service:\n")
		body.WriteString("  " + styleKey.Render("sudo systemctl enable --now quietclock") + "\n\n")
		body.WriteString("Or preview with simulated 12th gen Intel sensors:\n")
		body.WriteString("  " + styleKey.Render("quietclock --demo") + "\n\n")
		body.WriteString(styleMuted.Render("Retrying automatically... Press q to quit."))
	} else {
		body.WriteString("Connecting to quietclock daemon...")
	}
	return styleBox.Width(minInt(w-2, 76)).Render(body.String())
}

func (m Model) renderHeader(w int) string {
	st := m.status
	tel := st.Telemetry

	brand := styleTitle.Render(" QUIETCLOCK ")
	ver := styleMuted.Render(" " + st.Version)

	pCount, eCount := countCoreTypes(tel.Cores)
	archTag := fmt.Sprintf("%d threads", len(tel.Cores))
	if tel.IsHybrid {
		archTag = fmt.Sprintf("Hybrid %dP+%dE", pCount, eCount)
	}
	cpuLabel := truncate(tel.CPUModel, maxInt(16, w-62))
	left := brand + ver + "  " + styleBold.Render(cpuLabel) + " " + styleMuted.Render("· "+archTag)

	// Right badges: Phase pill + Power + Demo/RO
	phasePill := renderPhaseBadge(st.Phase, st.SustainedLoadMS, st.Profiles[st.ActiveProfile].BoostDelayMS)
	powerBadge := renderPowerBadge(tel.Power)
	var extra string
	if st.DemoMode {
		extra = " " + lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(colorPurple).Padding(0, 1).Render("DEMO")
	} else if st.ReadOnly {
		extra = " " + lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(colorYellow).Padding(0, 1).Render("READ-ONLY")
	}
	right := phasePill + " " + powerBadge + extra

	gap := w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	line := left + strings.Repeat(" ", gap) + right
	return lipgloss.NewStyle().MarginBottom(0).Render(line)
}

func (m Model) renderUpperSection(w int) string {
	leftW := 39
	if w < 90 {
		leftW = 35
	}
	rightW := w - leftW - 1
	if rightW < 36 {
		rightW = 36
	}

	leftPanel := m.renderProfilesPanel(leftW - 2)
	rightPanel := m.renderTelemetryPanel(rightW - 2)

	// Equalize heights
	h := maxInt(lipgloss.Height(leftPanel), lipgloss.Height(rightPanel))
	leftBox := styleBox.Width(leftW - 2).Height(h).Render(leftPanel)
	rightBox := styleBox.Width(rightW - 2).Height(h).Render(rightPanel)
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", rightBox)
}

func (m Model) renderProfilesPanel(innerW int) string {
	st := m.status
	var sb strings.Builder
	sb.WriteString(styleSectionHeader.Render("PROFILES"))
	sb.WriteString("  " + styleMuted.Render("1-"+fmt.Sprint(len(st.ProfileOrder))+" / ↑↓ Enter") + "\n")

	for i, name := range st.ProfileOrder {
		p := st.Profiles[name]
		isActive := name == st.ActiveProfile
		isCursor := i == m.cursor

		icon := profileIcon(name)
		num := fmt.Sprintf("%d", i+1)
		prefix := "  "
		if isCursor {
			prefix = "▸ "
		}
		activeDot := " "
		if isActive {
			activeDot = "●"
		}

		label := fmt.Sprintf("%s%s %s %-11s %2.0f°C", prefix, num, icon, name, p.TargetTempC)
		if isActive {
			rowStyle := lipgloss.NewStyle().Bold(true).Foreground(colorGreen)
			if isCursor {
				rowStyle = rowStyle.Background(colorPanelBG)
			}
			sb.WriteString(rowStyle.Width(innerW).Render(label+" "+activeDot) + "\n")
		} else if isCursor {
			sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("255")).Background(colorPanelBG).Width(innerW).Render(label) + "\n")
		} else {
			sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("250")).Width(innerW).Render(label) + "\n")
		}
	}

	// Active profile details & live tuning
	prof := st.Profiles[st.ActiveProfile]
	sb.WriteString("\n")
	sb.WriteString(styleSectionHeader.Render("ACTIVE POLICY: " + strings.ToUpper(st.ActiveProfile)) + "\n")
	sb.WriteString(lipgloss.NewStyle().Foreground(colorMuted).Width(innerW).Render(prof.Description) + "\n\n")

	sb.WriteString(fmt.Sprintf("%s %s %s\n",
		styleMuted.Render("Target Temp:"),
		lipgloss.NewStyle().Bold(true).Foreground(tempColor(st.Telemetry.PackageTempC, prof.TargetTempC)).Render(fmt.Sprintf("%.0f°C", prof.TargetTempC)),
		styleMuted.Render("(+/-)")))

	sb.WriteString(fmt.Sprintf("%s %s %s\n",
		styleMuted.Render("P-Core Cap: "),
		styleBold.Render(fmt.Sprintf("%.0f%% → %.0f%%", prof.PCoreCruisePct, prof.PCoreBoostPct)),
		styleMuted.Render("([/])")))

	if st.Telemetry.IsHybrid {
		sb.WriteString(fmt.Sprintf("%s %s\n",
			styleMuted.Render("E-Core Cap: "),
			styleBold.Render(fmt.Sprintf("%.0f%% → %.0f%%", prof.ECoreCruisePct, prof.ECoreBoostPct))))
	}

	turboLabel := string(prof.TurboMode)
	eppLabel := prof.EPP
	if eppLabel == "" {
		eppLabel = "stock"
	}
	sb.WriteString(fmt.Sprintf("%s %-7s  %s %s\n",
		styleMuted.Render("Turbo:"), styleBold.Render(turboLabel),
		styleMuted.Render("EPP:"), styleBold.Render(eppLabel)))

	if prof.PL1Watts > 0 || prof.PL2Watts > 0 {
		sb.WriteString(fmt.Sprintf("%s %.0fW / %.0fW\n",
			styleMuted.Render("RAPL PL1/2: "), prof.PL1Watts, prof.PL2Watts))
	}

	fanLimitLabel := fmt.Sprintf("max %.0f%%", prof.FanMaxPct)
	if prof.FanMode == config.FanModeFixed {
		fanLimitLabel = fmt.Sprintf("%.0f%%", prof.FanFixedPct)
	} else if prof.FanMode == config.FanModeAuto {
		fanLimitLabel = "BIOS"
	}
	sb.WriteString(fmt.Sprintf("%s %s %s\n",
		styleMuted.Render("Fan Mode:   "),
		styleBold.Render(fmt.Sprintf("%s · %s", prof.FanMode, fanLimitLabel)),
		styleMuted.Render("(f / ,.)")))

	if prof.PlatformProfile != "" {
		acpiState := prof.PlatformProfile
		if st.FanPlatformActive != "" {
			acpiState = st.FanPlatformActive
		} else if st.Telemetry.FanControl.PlatformProfile != "" {
			acpiState = st.Telemetry.FanControl.PlatformProfile
		}
		sb.WriteString(fmt.Sprintf("%s %s\n",
			styleMuted.Render("ACPI Prof:  "),
			styleBold.Render(acpiState)))
	}

	autoBat := lipgloss.NewStyle().Foreground(colorMuted).Render("OFF")
	if st.AutoBatterySwitch {
		autoBat = lipgloss.NewStyle().Foreground(colorGreen).Bold(true).Render("ON (" + st.BatteryProfile + ")")
	}
	sb.WriteString(fmt.Sprintf("%s %s %s", styleMuted.Render("Auto-Bat:   "), autoBat, styleMuted.Render("(a)")))

	return sb.String()
}

func (m Model) renderTelemetryPanel(innerW int) string {
	st := m.status
	tel := st.Telemetry
	prof := st.Profiles[st.ActiveProfile]
	fc := tel.FanControl

	var sb strings.Builder
	sb.WriteString(styleSectionHeader.Render("LIVE TELEMETRY & DYNAMIC GUARD") + "\n")

	// KPI metrics block
	tColor := tempColor(tel.PackageTempC, prof.TargetTempC)
	barW := maxInt(10, innerW-38)

	tempStr := fmt.Sprintf("%4.1f°C / %.0f°C", tel.PackageTempC, prof.TargetTempC)
	tempBar := RenderProgressBar(tel.PackageTempC/100.0, barW, tColor)
	sb.WriteString(fmt.Sprintf("%-9s %s  %s\n",
		styleMuted.Render("Pkg Temp"),
		lipgloss.NewStyle().Bold(true).Foreground(tColor).Render(fmt.Sprintf("%-16s", tempStr)),
		tempBar))

	loadColor := colorAccent
	if tel.TotalLoadPct >= prof.BoostLoadPct {
		loadColor = colorYellow
	}
	loadStr := fmt.Sprintf("%4.1f%% (pk %.0f%%)", tel.TotalLoadPct, tel.MaxCoreLoad)
	loadBar := RenderProgressBar(tel.TotalLoadPct/100.0, barW, loadColor)
	sb.WriteString(fmt.Sprintf("%-9s %s  %s\n",
		styleMuted.Render("CPU Load"),
		lipgloss.NewStyle().Bold(true).Foreground(loadColor).Render(fmt.Sprintf("%-16s", loadStr)),
		loadBar))

	// Fan Speed / EC / Policy KPI
	fanText, fanColor, fanRatio := formatFanKPI(st)
	sb.WriteString(fmt.Sprintf("%-9s %s  %s\n",
		styleMuted.Render("Fan     "),
		lipgloss.NewStyle().Bold(true).Foreground(fanColor).Render(fmt.Sprintf("%-16s", fanText)),
		RenderProgressBar(fanRatio, barW, fanColor)))

	// Package Power (RAPL) + Live Ceilings
	powerStr := "N/A"
	powerRatio := 0.0
	if tel.RAPL.Available {
		powerStr = fmt.Sprintf("%4.1fW (%.0f/%.0fW)", tel.RAPL.PowerWatts, tel.RAPL.PL1Watts, tel.RAPL.PL2Watts)
		maxW := tel.RAPL.MaxPL2W
		if maxW <= 0 {
			maxW = 55
		}
		powerRatio = tel.RAPL.PowerWatts / maxW
	}
	sb.WriteString(fmt.Sprintf("%-9s %s  %s\n",
		styleMuted.Render("Pkg Pwr "),
		lipgloss.NewStyle().Bold(true).Foreground(colorPurple).Render(fmt.Sprintf("%-16s", powerStr)),
		RenderProgressBar(powerRatio, barW, colorPurple)))

	// Dynamic controller internals summary
	turboState := lipgloss.NewStyle().Foreground(colorGreen).Render("OFF (Quiet)")
	if tel.TurboEnabled {
		turboState = lipgloss.NewStyle().Foreground(colorYellow).Render("ON")
	}
	thermalStr := lipgloss.NewStyle().Foreground(colorGreen).Render("0% trim")
	if st.ThermalPenaltyPct > 0.5 {
		thermalStr = lipgloss.NewStyle().Foreground(colorOrange).Bold(true).Render(fmt.Sprintf("-%.0f%% trim", st.ThermalPenaltyPct))
	}
	sb.WriteString(fmt.Sprintf("\n%s P:%s  E:%s  Turbo:%s  Guard:%s\n",
		styleMuted.Render("Dynamic Cap:"),
		styleBold.Render(fmt.Sprintf("%.0f%%", st.PCoreCapPct)),
		styleBold.Render(fmt.Sprintf("%.0f%%", st.ECoreCapPct)),
		turboState,
		thermalStr))

	// Fan Control line
	sb.WriteString(renderFanControlLine(st, fc, prof, innerW) + "\n")

	// Sparklines
	sparkW := maxInt(16, innerW-20)
	temps := make([]float64, len(st.History))
	freqs := make([]float64, len(st.History))
	watts := make([]float64, len(st.History))
	fanPcts := make([]float64, len(st.History))
	for i, h := range st.History {
		temps[i] = h.TempC
		freqs[i] = h.AvgFreqMHz
		watts[i] = h.PowerWatts
		fanPcts[i] = h.FanPct
	}

	avgCurMHz := 0.0
	avgCapMHz := 0.0
	maxPossibleMHz := 4500.0
	if len(st.History) > 0 {
		last := st.History[len(st.History)-1]
		avgCurMHz = last.AvgFreqMHz
		avgCapMHz = last.CapFreqMHz
	}
	if len(tel.Cores) > 0 {
		var mx int64
		for _, c := range tel.Cores {
			if c.MaxFreqKHz > mx {
				mx = c.MaxFreqKHz
			}
		}
		if mx > 0 {
			maxPossibleMHz = float64(mx) / 1000.0
		}
	}

	sb.WriteString("\n" + styleSectionHeader.Render("HISTORY (LAST ~20s)") + "\n")
	sb.WriteString(fmt.Sprintf("%-10s %s %s\n",
		styleMuted.Render("Temp °C"),
		RenderSparkline(temps, sparkW, 30, 95, tColor),
		styleMuted.Render(fmt.Sprintf("%4.0f°C", tel.PackageTempC))))
	sb.WriteString(fmt.Sprintf("%-10s %s %s\n",
		styleMuted.Render("Clock GHz"),
		RenderSparkline(freqs, sparkW, 400, maxPossibleMHz, colorAccent),
		styleMuted.Render(fmt.Sprintf("%4.2fG", avgCurMHz/1000.0))))
	if tel.RAPL.Available {
		sb.WriteString(fmt.Sprintf("%-10s %s %s\n",
			styleMuted.Render("Power W"),
			RenderSparkline(watts, sparkW, 0, 50, colorPurple),
			styleMuted.Render(fmt.Sprintf("%4.1fW", tel.RAPL.PowerWatts))))
	} else {
		sb.WriteString(fmt.Sprintf("%-10s %s\n",
			styleMuted.Render("Avg Cap"),
			styleMuted.Render(fmt.Sprintf("%.2f GHz", avgCapMHz/1000.0))))
	}
	if fc.DirectControl || len(tel.Fans) > 0 {
		curFanPct := st.FanAppliedPct
		if len(tel.Fans) > 0 && tel.Fans[0].SpeedPct >= 0 {
			curFanPct = tel.Fans[0].SpeedPct
		}
		sb.WriteString(fmt.Sprintf("%-10s %s %s",
			styleMuted.Render("Fan %"),
			RenderSparkline(fanPcts, sparkW, 0, 100, fanColor),
			styleMuted.Render(fmt.Sprintf("%3.0f%%", curFanPct))))
	}

	if st.LastError != "" {
		sb.WriteString("\n" + lipgloss.NewStyle().Foreground(colorRed).Render("⚠ "+truncate(st.LastError, innerW-2)))
	}

	return sb.String()
}

func formatFanKPI(st controller.Status) (string, lipgloss.Color, float64) {
	tel := st.Telemetry
	fc := tel.FanControl

	if len(tel.Fans) > 0 {
		f := tel.Fans[0]
		pct := f.SpeedPct
		if pct < 0 && fc.DirectControl {
			pct = st.FanAppliedPct
		}

		// Determine color from speed / RPM
		color := colorGreen
		ratio := 0.0
		if pct >= 0 {
			ratio = pct / 100.0
			switch {
			case pct <= 5:
				color = colorGreen
			case pct < 45:
				color = colorAccent
			case pct < 75:
				color = colorYellow
			default:
				color = colorRed
			}
		} else if f.RPM > 0 {
			ratio = float64(f.RPM) / 5000.0
			switch {
			case f.RPM < 2200:
				color = colorAccent
			case f.RPM < 3400:
				color = colorYellow
			default:
				color = colorRed
			}
		}

		switch {
		case f.RPM == 0 && pct >= 0:
			return fmt.Sprintf("0 RPM (%.0f%% Off)", pct), colorGreen, 0
		case f.RPM == 0:
			return "0 RPM (Silent)", colorGreen, 0
		case f.RPM > 0 && pct >= 0:
			return fmt.Sprintf("%d RPM (%.0f%%)", f.RPM, pct), color, ratio
		case f.RPM > 0:
			return fmt.Sprintf("%d RPM", f.RPM), color, ratio
		case pct >= 0:
			if pct <= 0.5 {
				return fmt.Sprintf("0%% (%s)", f.Source), colorGreen, 0
			}
			return fmt.Sprintf("%.0f%% (%s)", pct, f.Source), color, ratio
		}
	}

	if fc.DirectControl {
		pct := st.FanAppliedPct
		c := colorAccent
		if pct <= 0.5 {
			c = colorGreen
		} else if pct >= 75 {
			c = colorRed
		}
		return fmt.Sprintf("%.0f%% (%s)", pct, fc.Backend), c, pct / 100.0
	}

	if fc.PlatformProfileAvail {
		active := st.FanPlatformActive
		if active == "" {
			active = fc.PlatformProfile
		}
		if active == "" {
			active = "active"
		}
		c := colorAccent
		if active == "low-power" || active == "quiet" {
			c = colorGreen
		} else if active == "performance" {
			c = colorYellow
		}
		return "EC: " + active, c, 0
	}

	return "N/A (run probe)", colorMuted, 0
}

func renderFanControlLine(st controller.Status, fc hardware.FanControlInfo, prof config.Profile, innerW int) string {
	backend := fc.Backend
	if backend == "" {
		backend = "none"
	}

	var modeBadge string
	switch {
	case st.FanEmergency:
		modeBadge = lipgloss.NewStyle().Foreground(colorRed).Bold(true).Render("EMERGENCY 100%")
	case !fc.DirectControl:
		if fc.PlatformProfileAvail {
			active := st.FanPlatformActive
			if active == "" {
				active = fc.PlatformProfile
			}
			modeBadge = lipgloss.NewStyle().Foreground(colorAccent).Render(fmt.Sprintf("POLICY (%s)", active))
		} else {
			modeBadge = lipgloss.NewStyle().Foreground(colorMuted).Render("READ-ONLY (run probe)")
		}
	case prof.FanMode == config.FanModeAuto:
		modeBadge = lipgloss.NewStyle().Foreground(colorMuted).Render("BIOS AUTO")
	case prof.FanMode == config.FanModeFixed:
		modeBadge = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).Render(fmt.Sprintf("FIXED %.0f%%", st.FanAppliedPct))
	default:
		modeBadge = lipgloss.NewStyle().Foreground(colorGreen).Bold(true).Render(
			fmt.Sprintf("CURVE %.0f%% (max %.0f%%)", st.FanAppliedPct, prof.FanMaxPct))
	}

	line := fmt.Sprintf("%s %s  %s %s",
		styleMuted.Render("Fan Control:"),
		modeBadge,
		styleMuted.Render("Backend:"),
		styleBold.Render(backend))

	if st.Telemetry.GPUTempC > 0 {
		gpuColor := tempColor(st.Telemetry.GPUTempC, prof.TargetTempC+5)
		line += "  " + styleMuted.Render("GPU: ") + lipgloss.NewStyle().Bold(true).Foreground(gpuColor).Render(fmt.Sprintf("%.0f°C", st.Telemetry.GPUTempC))
	}

	if fc.PlatformProfileAvail && fc.DirectControl {
		active := st.FanPlatformActive
		if active == "" {
			active = fc.PlatformProfile
		}
		if active != "" {
			line += "  " + styleMuted.Render("ACPI:"+active)
		}
	}
	return truncate(line, innerW)
}

func (m Model) renderCoresPanel(w int) string {
	cores := m.status.Telemetry.Cores
	innerW := w - 4

	var sb strings.Builder
	legend := styleMuted.Render("  █ cur clock  ▒ dynamic cap  ░ silenced headroom")
	if m.status.Telemetry.IsHybrid {
		legend = "  " +
			lipgloss.NewStyle().Foreground(colorAccent).Render("P=Perf") + " " +
			lipgloss.NewStyle().Foreground(colorGreen).Render("E=Eff") + legend
	}
	sb.WriteString(styleSectionHeader.Render("PER-CORE CLOCKS & DYNAMIC CEILINGS") + legend + "\n")

	if len(cores) == 0 {
		sb.WriteString(styleMuted.Render("No cpufreq cores detected."))
		return styleBox.Width(w - 2).Render(sb.String())
	}

	cols := 2
	if innerW >= 112 && len(cores) >= 8 {
		cols = 4
	} else if innerW >= 88 && len(cores) >= 12 {
		cols = 3
	}
	colW := (innerW - (cols-1)*2) / cols
	barW := colW - 18
	if barW < 6 {
		barW = 6
	}

	rows := (len(cores) + cols - 1) / cols
	for r := 0; r < rows; r++ {
		var rowCells []string
		for c := 0; c < cols; c++ {
			idx := c*rows + r
			if idx >= len(cores) {
				rowCells = append(rowCells, strings.Repeat(" ", colW))
				continue
			}
			core := cores[idx]
			rowCells = append(rowCells, renderCoreCell(core, colW, barW))
		}
		sb.WriteString(strings.Join(rowCells, "  "))
		if r < rows-1 {
			sb.WriteString("\n")
		}
	}

	return styleBox.Width(w - 2).Render(sb.String())
}

func renderCoreCell(c hardware.CoreInfo, colW, barW int) string {
	tagColor := colorAccent
	capColor := lipgloss.Color("24")
	prefix := "C"
	switch c.Type {
	case hardware.CoreP:
		prefix = "P"
		tagColor = colorAccent
		capColor = lipgloss.Color("31")
	case hardware.CoreE:
		prefix = "E"
		tagColor = colorGreen
		capColor = lipgloss.Color("29")
	}

	tag := lipgloss.NewStyle().Bold(true).Foreground(tagColor).Render(fmt.Sprintf("%s%02d", prefix, c.ID))
	bar := RenderClockBar(c.CurFreqKHz, c.CapFreqKHz, c.MaxFreqKHz, barW, tagColor, capColor)
	freq := fmt.Sprintf("%4.2fG", float64(c.CurFreqKHz)/1e6)
	load := styleMuted.Render(fmt.Sprintf("%3.0f%%", c.LoadPct))
	cell := fmt.Sprintf("%s %s %s %s", tag, bar, freq, load)
	return lipgloss.NewStyle().Width(colW).Render(cell)
}

func (m Model) renderFooter(w int) string {
	keys := strings.Join([]string{
		styleKey.Render("1-5") + styleMuted.Render(" Profile"),
		styleKey.Render("+/-") + styleMuted.Render(" Temp"),
		styleKey.Render("[/]") + styleMuted.Render(" CPU%"),
		styleKey.Render("f") + styleMuted.Render(" Fan"),
		styleKey.Render(",/.") + styleMuted.Render(" Fan%"),
		styleKey.Render("p") + styleMuted.Render(" Pause"),
		styleKey.Render("a") + styleMuted.Render(" Bat"),
		styleKey.Render("s") + styleMuted.Render(" Save"),
		styleKey.Render("q") + styleMuted.Render(" Quit"),
	}, " ")

	if m.toast != "" {
		toastStr := lipgloss.NewStyle().Bold(true).Foreground(colorGreen).Render("✓ " + m.toast)
		if strings.HasPrefix(m.toast, "Error:") {
			toastStr = lipgloss.NewStyle().Bold(true).Foreground(colorRed).Render("✗ " + m.toast)
		}
		gap := w - lipgloss.Width(keys) - lipgloss.Width(toastStr)
		if gap >= 2 {
			return keys + strings.Repeat(" ", gap) + toastStr
		}
		return toastStr
	}
	return keys
}

func renderPhaseBadge(phase controller.Phase, sustainedMS int64, delayMS int) string {
	base := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Padding(0, 1)
	switch phase {
	case controller.PhaseCruise:
		return base.Background(colorGreen).Render("● CRUISE")
	case controller.PhaseArming:
		return base.Background(colorYellow).Render(fmt.Sprintf("◐ ARMING %.1fs/%.1fs", float64(sustainedMS)/1000.0, float64(delayMS)/1000.0))
	case controller.PhaseBoost:
		return base.Background(colorAccent).Render("▲ BOOST")
	case controller.PhaseThermal:
		return base.Background(colorOrange).Render("◆ THERMAL GUARD")
	case controller.PhaseEmergency:
		return base.Background(colorRed).Render("▲ EMERGENCY")
	case controller.PhasePaused:
		return base.Background(colorMuted).Render("⏸ PAUSED")
	default:
		return base.Background(colorDim).Render(string(phase))
	}
}

func renderPowerBadge(p hardware.PowerInfo) string {
	if !p.HasBattery {
		return styleMuted.Render("⚡ AC")
	}
	if p.OnAC {
		return lipgloss.NewStyle().Foreground(colorGreen).Render(fmt.Sprintf("⚡ AC %d%%", p.BatteryPct))
	}
	c := colorYellow
	if p.BatteryPct <= 20 {
		c = colorRed
	}
	return lipgloss.NewStyle().Foreground(c).Render(fmt.Sprintf("🔋 BAT %d%%", p.BatteryPct))
}

func profileIcon(name string) string {
	switch name {
	case "silent":
		return "☾"
	case "quiet":
		return "❄"
	case "balanced":
		return "⚖"
	case "performance":
		return "⚡"
	case "battery":
		return "✦"
	default:
		return "◆"
	}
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

func countCoreTypes(cores []hardware.CoreInfo) (int, int) {
	var p, e int
	for _, c := range cores {
		if c.Type == hardware.CoreP {
			p++
		} else if c.Type == hardware.CoreE {
			e++
		}
	}
	return p, e
}

func truncate(s string, maxLen int) string {
	if maxLen <= 3 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
