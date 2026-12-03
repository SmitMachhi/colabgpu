// theme.go defines the TrueColor terminal palette, hairline rules, meters, and modular tiles.
package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const contentWidth = 75

// palette holds ANSI TrueColor codes, or empty strings when color is off.
type palette struct {
	Orange, Cyan, Mint, Amber, Red, Slate, White, Bold, Dim, Reset string
}

// newPalette builds the retro-futuristic TrueColor terminal scheme.
func newPalette(color bool) palette {
	if !color {
		return palette{}
	}
	return palette{
		Orange: "\x1b[38;2;255;85;0m",
		Cyan:   "\x1b[38;2;0;212;255m",
		Mint:   "\x1b[38;2;57;255;136m",
		Amber:  "\x1b[38;2;255;212;0m",
		Red:    "\x1b[38;2;255;59;48m",
		Slate:  "\x1b[38;2;96;106;116m",
		White:  "\x1b[38;2;242;244;248m",
		Bold:   "\x1b[1m",
		Dim:    "\x1b[2m",
		Reset:  "\x1b[0m",
	}
}

// UseColor decides if ANSI color should be emitted to w.
func UseColor(w io.Writer, forcePlain bool) bool {
	if forcePlain || os.Getenv("NO_COLOR") != "" {
		return false
	}
	if os.Getenv("FORCE_COLOR") != "" {
		return true
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// visibleLen counts displayed runes, ignoring CSI escape sequences.
func visibleLen(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		n++
		i += size
	}
	return n
}

// padRight pads s with spaces so its visible rune width equals width.
func padRight(s string, width int) string {
	v := visibleLen(s)
	if v >= width {
		return s
	}
	return s + strings.Repeat(" ", width-v)
}

// rule draws a 75-col hairline divider with a 2-space left margin.
func rule(p palette) string {
	return "  " + p.Slate + strings.Repeat("─", contentWidth) + p.Reset
}

// miniBar renders a crisp micro-square level meter of width cells.
func miniBar(ratio float64, width int, p palette, fillColor string) string {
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
	return fillColor + strings.Repeat("▪", filled) + p.Slate + strings.Repeat("▫", width-filled) + p.Reset
}

// tile represents one 18-col modular hardware KPI card.
type tile struct {
	DotColor, Label, Value, Sub string
}

// renderTiles draws 4 side-by-side 18-col modular tiles aligned to 75 cols.
func renderTiles(w io.Writer, p palette, tiles []tile) {
	if len(tiles) == 0 {
		return
	}
	top := make([]string, len(tiles))
	r1 := make([]string, len(tiles))
	r2 := make([]string, len(tiles))
	r3 := make([]string, len(tiles))
	bot := make([]string, len(tiles))

	for i, t := range tiles {
		top[i] = p.Slate + "┌────────────────┐" + p.Reset
		bot[i] = p.Slate + "└────────────────┘" + p.Reset
		l1 := t.DotColor + "● " + p.Slate + trimStr(t.Label, 12) + p.Reset
		l2 := p.White + p.Bold + trimStr(t.Value, 14) + p.Reset
		l3 := p.Slate + trimStr(t.Sub, 14) + p.Reset
		r1[i] = p.Slate + "│ " + p.Reset + padRight(l1, 14) + p.Slate + " │" + p.Reset
		r2[i] = p.Slate + "│ " + p.Reset + padRight(l2, 14) + p.Slate + " │" + p.Reset
		r3[i] = p.Slate + "│ " + p.Reset + padRight(l3, 14) + p.Slate + " │" + p.Reset
	}
	for _, row := range [][]string{top, r1, r2, r3, bot} {
		fmt.Fprintln(w, "  "+strings.Join(row, " "))
	}
}
