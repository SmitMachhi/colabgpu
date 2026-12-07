// visuals.go renders data-driven Unicode bars, VRAM/CU gauges, sparklines, and hairline cards.
package tui

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

func maxEligibleVRAM(gpus []string) int {
	best := 1
	for _, g := range gpus {
		if gb := catalog.ChipVRAMGB(g); gb > best {
			best = gb
		}
	}
	return best
}

func formatGPUCapacityBar(vramGB, maxVRAM int) string {
	if vramGB <= 0 {
		return ""
	}
	const width = 10
	fill := int(math.Round((float64(vramGB) / float64(maxVRAM)) * width))
	if fill < 1 {
		fill = 1
	}
	if fill > width {
		fill = width
	}
	clr := "\x1b[2m"
	if vramGB >= 80 {
		clr = "\x1b[32m"
	} else if vramGB >= 24 {
		clr = "\x1b[36m"
	}
	return fmt.Sprintf("%s  \x1b[2m%2d GB\x1b[0m", thinRail(fill, width, clr), vramGB)
}

func formatVRAMGauge(modelBytes int64, vramGB int) string {
	if vramGB <= 0 || modelBytes <= 0 {
		return "-"
	}
	const width = 14
	sizeGB := float64(modelBytes) / 1e9
	if sizeGB <= float64(vramGB)*0.85 {
		fill := int(math.Round((sizeGB / float64(vramGB)) * width))
		if fill < 1 {
			fill = 1
		}
		if fill > width {
			fill = width
		}
		freeKV := math.Max(0, float64(vramGB)-sizeGB)
		return fmt.Sprintf("%s  \x1b[2m%.1f / %d GB · %.1f GB KV free\x1b[0m",
			thinRail(fill, width, "\x1b[32m"), sizeGB, vramGB, freeKV)
	}
	spill := math.Max(0, sizeGB-float64(vramGB))
	return fmt.Sprintf("%s  \x1b[33m%.0f / %d GB · +%.0f GB CPU spill\x1b[0m",
		thinRail(width, width, "\x1b[33m"), sizeGB, vramGB, spill)
}

func formatSparkline(samples []float64) string {
	if len(samples) < 2 {
		return ""
	}
	if len(samples) > 12 {
		samples = samples[len(samples)-12:]
	}
	minV, maxV := samples[0], samples[0]
	for _, s := range samples[1:] {
		if s < minV {
			minV = s
		}
		if s > maxV {
			maxV = s
		}
	}
	blocks := []rune("▁▂▃▄▅▆▇█")
	var out strings.Builder
	for _, s := range samples {
		idx := 5
		if maxV > minV {
			idx = int(math.Round(((s - minV) / (maxV - minV)) * float64(len(blocks)-1)))
		}
		out.WriteRune(blocks[idx])
	}
	latest, color := samples[len(samples)-1], "\x1b[33m"
	if latest >= 25 {
		color = "\x1b[32m"
	} else if latest >= 10 {
		color = "\x1b[36m"
	}
	return color + out.String() + "\x1b[0m"
}

func formatCUFuel(balance, burnRate float64) string {
	cost := FormatCostLine(balance, burnRate)
	if burnRate <= 0 || balance <= 0 || cost == "" {
		return cost
	}
	const width = 8
	hrs := balance / burnRate
	fill := int(math.Round((hrs / 40.0) * width))
	if fill < 1 {
		fill = 1
	}
	if fill > width {
		fill = width
	}
	color := "\x1b[31m"
	if hrs >= 20 {
		color = "\x1b[32m"
	} else if hrs >= 5 {
		color = "\x1b[33m"
	}
	return fmt.Sprintf("%s  %s", thinRail(fill, width, color), cost)
}

func thinRail(fill, width int, color string) string {
	if width <= 0 {
		width = 10
	}
	if fill < 0 {
		fill = 0
	}
	if fill > width {
		fill = width
	}
	if fill == 0 {
		return "\x1b[2m" + strings.Repeat("─", width) + "\x1b[0m"
	}
	if fill == width {
		return color + strings.Repeat("━", width) + "\x1b[0m"
	}
	return color + strings.Repeat("━", fill) + "\x1b[0m\x1b[2m" + strings.Repeat("─", width-fill) + "\x1b[0m"
}

func writeCardBox(w *bytes.Buffer, title string, lines []string) {
	inner := 58
	if tw := visibleWidth(title) + 4; tw > inner {
		inner = tw
	}
	for _, l := range lines {
		if lw := visibleWidth(l) + 2; lw > inner {
			inner = lw
		}
	}
	dash := inner - visibleWidth(title) - 3
	if dash < 1 {
		dash = 1
	}
	fmt.Fprintf(w, "  \x1b[2m╭─ \x1b[0m\x1b[1m%s\x1b[0m \x1b[2m%s╮\x1b[0m\n", title, strings.Repeat("─", dash))
	for _, l := range lines {
		pad := inner - visibleWidth(l) - 2
		if pad < 0 {
			pad = 0
		}
		fmt.Fprintf(w, "  \x1b[2m│\x1b[0m %s%s \x1b[2m│\x1b[0m\n", l, strings.Repeat(" ", pad))
	}
	fmt.Fprintf(w, "  \x1b[2m╰%s╯\x1b[0m\n", strings.Repeat("─", inner))
}

func visibleWidth(s string) int {
	var clean strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			for i++; i < len(s) && s[i] != 'm'; i++ {
			}
			continue
		}
		clean.WriteByte(s[i])
	}
	return utf8.RuneCountInString(clean.String())
}
