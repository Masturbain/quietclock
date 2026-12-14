package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	colorAccent = lipgloss.Color("81")  // cyan
	colorGreen  = lipgloss.Color("78")  // mint
	colorYellow = lipgloss.Color("221") // amber
	colorOrange = lipgloss.Color("209")
	colorRed    = lipgloss.Color("203")
	colorPurple = lipgloss.Color("141")
	colorText   = lipgloss.Color("252")
	colorMuted  = lipgloss.Color("245")
	colorDim    = lipgloss.Color("238")
	colorInk    = lipgloss.Color("16")

	styleMuted = fg(colorMuted)
	styleBold  = lipgloss.NewStyle().Bold(true).Foreground(colorText)
	styleKey   = lipgloss.NewStyle().Bold(true).Foreground(colorAccent)
)

func fg(c lipgloss.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

func pill(text string, bg lipgloss.Color) string {
	return lipgloss.NewStyle().Bold(true).Foreground(colorInk).Background(bg).Padding(0, 1).Render(text)
}

// panel draws a rounded box exactly width columns wide with the title set into
// its top border. Lines that do not fit are cut, never wrapped.
func panel(title, body string, width int) string {
	inner := width - 4
	border := fg(colorDim)
	head := ""
	if title != "" {
		head = " " + lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render(ansi.Truncate(title, inner-2, "…")) + " "
	}
	var sb strings.Builder
	sb.WriteString(border.Render("╭─") + head + border.Render(strings.Repeat("─", max(0, width-3-lipgloss.Width(head)))+"╮"))
	for _, line := range strings.Split(body, "\n") {
		line = ansi.Truncate(line, inner, "…")
		sb.WriteString("\n" + border.Render("│ ") + line + strings.Repeat(" ", max(0, inner-lipgloss.Width(line))) + border.Render(" │"))
	}
	sb.WriteString("\n" + border.Render("╰"+strings.Repeat("─", max(0, width-2))+"╯"))
	return sb.String()
}

// spread puts left and right at the two ends of a line.
func spread(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return ansi.Truncate(left+" "+right, width, "…")
	}
	return left + strings.Repeat(" ", gap) + right
}

func keyHints(pairs ...string) string {
	parts := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, styleKey.Render(pairs[i])+" "+styleMuted.Render(pairs[i+1]))
	}
	return strings.Join(parts, "  ")
}
