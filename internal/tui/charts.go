package tui

import (
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// canvas is a character grid that draws lines with braille dots (2x4 per cell)
// and lets single glyphs be stamped on top.
type canvas struct {
	w, h  int
	dots  []rune
	color []lipgloss.Color
	glyph []rune
}

func newCanvas(w, h int) *canvas {
	n := w * h
	return &canvas{w: w, h: h, dots: make([]rune, n), color: make([]lipgloss.Color, n), glyph: make([]rune, n)}
}

var brailleBit = [4][2]rune{{0x01, 0x08}, {0x02, 0x10}, {0x04, 0x20}, {0x40, 0x80}}

// dot sets one braille dot. x runs 0..2w-1 left to right, y 0..4h-1 top to bottom.
func (c *canvas) dot(x, y int, col lipgloss.Color) {
	if x < 0 || y < 0 || x >= c.w*2 || y >= c.h*4 {
		return
	}
	i := (y/4)*c.w + x/2
	c.dots[i] |= brailleBit[y%4][x%2]
	c.color[i] = col
}

// line connects two points in unit coordinates (0..1, y upward).
func (c *canvas) line(x0, y0, x1, y1 float64, col lipgloss.Color) {
	ax, ay := c.toDot(x0, y0)
	bx, by := c.toDot(x1, y1)
	steps := max(abs(bx-ax), abs(by-ay), 1)
	for s := 0; s <= steps; s++ {
		t := float64(s) / float64(steps)
		c.dot(ax+int(math.Round(t*float64(bx-ax))), ay+int(math.Round(t*float64(by-ay))), col)
	}
}

func (c *canvas) toDot(x, y float64) (int, int) {
	return int(math.Round(unit(x) * float64(c.w*2-1))), int(math.Round((1 - unit(y)) * float64(c.h*4-1)))
}

// cell returns the column and row holding the unit-coordinate point.
func (c *canvas) cell(x, y float64) (int, int) {
	dx, dy := c.toDot(x, y)
	return dx / 2, dy / 4
}

// stamp places a glyph at a cell.
func (c *canvas) stamp(col, row int, g rune, color lipgloss.Color) {
	if col < 0 || row < 0 || col >= c.w || row >= c.h {
		return
	}
	c.glyph[row*c.w+col] = g
	c.color[row*c.w+col] = color
}

// guide draws a vertical marker behind everything already drawn.
func (c *canvas) guide(x float64, g rune, color lipgloss.Color) {
	col, _ := c.cell(x, 0)
	for row := 0; row < c.h; row++ {
		if i := row*c.w + col; c.dots[i] == 0 && c.glyph[i] == 0 {
			c.stamp(col, row, g, color)
		}
	}
}

func (c *canvas) rows() []string {
	out := make([]string, c.h)
	for r := 0; r < c.h; r++ {
		var line, run strings.Builder
		var runColor lipgloss.Color
		flush := func() {
			if run.Len() == 0 {
				return
			}
			if runColor == "" {
				line.WriteString(run.String())
			} else {
				line.WriteString(fg(runColor).Render(run.String()))
			}
			run.Reset()
		}
		for i := r * c.w; i < (r+1)*c.w; i++ {
			g, col := c.glyph[i], c.color[i]
			switch {
			case g != 0:
			case c.dots[i] != 0:
				g = 0x2800 | c.dots[i]
			default:
				g, col = ' ', ""
			}
			if col != runColor {
				flush()
				runColor = col
			}
			run.WriteRune(g)
		}
		flush()
		out[r] = line.String()
	}
	return out
}

// bar renders a progress bar for ratio in [0, 1].
func bar(ratio float64, width int, color lipgloss.Color) string {
	if width <= 0 {
		return ""
	}
	filled := int(unit(ratio)*float64(width) + 0.5)
	return fg(color).Render(strings.Repeat("━", filled)) + fg(colorDim).Render(strings.Repeat("─", width-filled))
}

// clockBar shows current clock (█), the dynamic cap (▒) and unused headroom (░).
func clockBar(curKHz, capKHz, maxKHz int64, width int, color lipgloss.Color) string {
	if width <= 0 || maxKHz <= 0 {
		return ""
	}
	cur := int(unit(float64(curKHz)/float64(maxKHz))*float64(width) + 0.5)
	ceiling := max(cur, int(unit(float64(capKHz)/float64(maxKHz))*float64(width)+0.5))
	return fg(color).Render(strings.Repeat("█", cur)) +
		fg(colorMuted).Render(strings.Repeat("▒", ceiling-cur)) +
		fg(colorDim).Render(strings.Repeat("░", width-ceiling))
}

func unit(v float64) float64 { return math.Min(1, math.Max(0, v)) }

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
