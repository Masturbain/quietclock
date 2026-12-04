package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var sparkBlocks = []rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// RenderSparkline renders a compact Unicode sparkline scaled between minVal and maxVal.
func RenderSparkline(values []float64, width int, minVal, maxVal float64, color lipgloss.Color) string {
	if width <= 0 {
		return ""
	}
	if len(values) == 0 {
		return lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Render(strings.Repeat("·", width))
	}

	// Sample or left-pad to exact width
	samples := make([]float64, width)
	hasData := make([]bool, width)
	if len(values) >= width {
		start := len(values) - width
		for i := 0; i < width; i++ {
			samples[i] = values[start+i]
			hasData[i] = true
		}
	} else {
		pad := width - len(values)
		for i, v := range values {
			samples[pad+i] = v
			hasData[pad+i] = true
		}
	}

	span := maxVal - minVal
	if span <= 0 {
		span = 1
	}

	var b strings.Builder
	emptyStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
	barStyle := lipgloss.NewStyle().Foreground(color)

	for i := 0; i < width; i++ {
		if !hasData[i] {
			b.WriteString(emptyStyle.Render("·"))
			continue
		}
		norm := (samples[i] - minVal) / span
		if norm < 0 {
			norm = 0
		}
		if norm > 1 {
			norm = 1
		}
		idx := int(norm*float64(len(sparkBlocks)-1) + 0.5)
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sparkBlocks) {
			idx = len(sparkBlocks) - 1
		}
		b.WriteString(barStyle.Render(string(sparkBlocks[idx])))
	}
	return b.String()
}

// RenderProgressBar renders a filled bar of given width for ratio in [0, 1].
func RenderProgressBar(ratio float64, width int, fillColor lipgloss.Color) string {
	if width <= 0 {
		return ""
	}
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	filled := int(ratio*float64(width) + 0.5)
	if filled > width {
		filled = width
	}
	empty := width - filled

	fillStr := lipgloss.NewStyle().Foreground(fillColor).Render(strings.Repeat("█", filled))
	emptyStr := lipgloss.NewStyle().Foreground(lipgloss.Color("238")).Render(strings.Repeat("░", empty))
	return fillStr + emptyStr
}

// RenderClockBar renders a dual-layer frequency bar:
//   - solid blocks (█) up to current frequency
//   - medium shade (▒) from current frequency up to dynamic cap
//   - dim dots (░) from dynamic cap up to hardware max frequency (the silenced headroom!)
func RenderClockBar(curKHz, capKHz, maxKHz int64, width int, activeColor, capColor lipgloss.Color) string {
	if width <= 0 || maxKHz <= 0 {
		return ""
	}
	curRatio := float64(curKHz) / float64(maxKHz)
	capRatio := float64(capKHz) / float64(maxKHz)
	if curRatio < 0 {
		curRatio = 0
	}
	if curRatio > 1 {
		curRatio = 1
	}
	if capRatio < curRatio {
		capRatio = curRatio
	}
	if capRatio > 1 {
		capRatio = 1
	}

	curCells := int(curRatio*float64(width) + 0.5)
	capCells := int(capRatio*float64(width) + 0.5)
	if curCells > width {
		curCells = width
	}
	if capCells > width {
		capCells = width
	}
	if capCells < curCells {
		capCells = curCells
	}
	headroom := width - capCells

	var sb strings.Builder
	if curCells > 0 {
		sb.WriteString(lipgloss.NewStyle().Foreground(activeColor).Render(strings.Repeat("█", curCells)))
	}
	if capCells-curCells > 0 {
		sb.WriteString(lipgloss.NewStyle().Foreground(capColor).Render(strings.Repeat("▒", capCells-curCells)))
	}
	if headroom > 0 {
		sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("237")).Render(strings.Repeat("░", headroom)))
	}
	return sb.String()
}
