// theme.go defines the Teenage Engineering TrueColor palette, bar meters, and OLED bezels.
package ui

import (
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const boxWidth = 78

// Palette holds ANSI TrueColor codes, or empty strings when color is off.
type Palette struct {
	Orange, Cyan, Mint, Amber, Red, Slate, White, Bold, Dim, Reset string
}

// NewPalette builds the TE OP-1 / Field OLED color scheme.
func NewPalette(color bool) Palette {
	if !color {
		return Palette{}
	}
	return Palette{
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

// VisibleLen counts displayed runes, ignoring CSI escape sequences.
func VisibleLen(s string) int {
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

// PadRight pads s with spaces so its visible rune width equals width.
func PadRight(s string, width int) string {
	v := VisibleLen(s)
	if v >= width {
		return s
	}
	return s + strings.Repeat(" ", width-v)
}

// Bar renders a segmented TE level meter of width cells.
func Bar(ratio float64, width int, p Palette, fillColor string) string {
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
	return fillColor + strings.Repeat("▰", filled) + p.Slate + strings.Repeat("▱", width-filled) + p.Reset
}

// TopBorder renders the top OLED bezel with left label and right status badge.
func TopBorder(p Palette, leftLabel, rightBadge string) string {
	left := "┌─ " + p.Orange + p.Bold + leftLabel + p.Reset + p.Slate + " "
	right := ""
	if rightBadge != "" {
		right = " " + rightBadge + p.Slate + " "
	}
	fill := boxWidth + 2 - VisibleLen(left) - VisibleLen(right) - 1
	if fill < 1 {
		fill = 1
	}
	return p.Slate + left + strings.Repeat("─", fill) + right + "┐" + p.Reset
}

// MidBorder renders an internal section divider inside the OLED bezel.
func MidBorder(p Palette, label string) string {
	head := "├─ " + p.Orange + label + p.Reset + p.Slate + " "
	fill := boxWidth + 2 - VisibleLen(head) - 1
	if fill < 1 {
		fill = 1
	}
	return p.Slate + head + strings.Repeat("─", fill) + "┤" + p.Reset
}

// BottomBorder renders the bottom OLED bezel.
func BottomBorder(p Palette) string {
	return p.Slate + "└" + strings.Repeat("─", boxWidth) + "┘" + p.Reset
}

// BoxRow frames content to exact boxWidth inner alignment.
func BoxRow(p Palette, content string) string {
	return p.Slate + "│ " + p.Reset + PadRight(content, boxWidth-2) + p.Slate + " │" + p.Reset
}
