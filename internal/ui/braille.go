// braille.go renders smooth Unicode Braille sine-wave graphics for the TE OLED UI.
package ui

import (
	"math"
	"strings"
)

// Canvas is a 2x4 sub-pixel Braille raster grid.
type Canvas struct {
	cols, rows int
	cells      []rune
}

// NewCanvas allocates a Braille pixel grid of cols*2 by rows*4 dots.
func NewCanvas(cols, rows int) *Canvas {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	return &Canvas{cols: cols, rows: rows, cells: make([]rune, cols*rows)}
}

// Set lights one Braille sub-pixel at (x, y).
func (c *Canvas) Set(x, y int) {
	if x < 0 || x >= c.cols*2 || y < 0 || y >= c.rows*4 {
		return
	}
	dots := [2][4]rune{
		{0x01, 0x02, 0x04, 0x40},
		{0x08, 0x10, 0x20, 0x80},
	}
	c.cells[(y/4)*c.cols+(x/2)] |= dots[x%2][y%4]
}

// DrawAxis draws a subtle dotted horizontal centerline.
func (c *Canvas) DrawAxis() {
	midY := (c.rows * 4) / 2
	for x := 0; x < c.cols*2; x += 3 {
		c.Set(x, midY)
	}
}

// DrawSine plots a continuous sine wave (or flatline when amp <= 0).
func (c *Canvas) DrawSine(cycles, phase, amp float64) {
	w, h := c.cols*2, c.rows*4
	if w == 0 || h == 0 {
		return
	}
	if amp <= 0 {
		midY := h / 2
		for x := 0; x < w; x++ {
			c.Set(x, midY)
		}
		return
	}
	mid := float64(h-1) / 2.0
	scale := mid * amp
	prevY := -1
	for x := 0; x < w; x++ {
		theta := (float64(x)/float64(w))*cycles*2*math.Pi + phase
		y := int(math.Round(mid - math.Sin(theta)*scale))
		c.Set(x, y)
		if prevY >= 0 {
			lo, hi := prevY, y
			if lo > hi {
				lo, hi = hi, lo
			}
			for yy := lo; yy <= hi; yy++ {
				c.Set(x, yy)
			}
		}
		prevY = y
	}
}

// Lines converts the raster grid into rows of Unicode Braille characters.
func (c *Canvas) Lines() []string {
	out := make([]string, c.rows)
	for r := 0; r < c.rows; r++ {
		var b strings.Builder
		b.Grow(c.cols * 3)
		for col := 0; col < c.cols; col++ {
			b.WriteRune(0x2800 | c.cells[r*c.cols+col])
		}
		out[r] = b.String()
	}
	return out
}
