// screen.go renders the TE OLED status deck and model tape rack.
package ui

import (
	"fmt"
	"io"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

// StatusView carries all telemetry rendered on the main TE status screen.
type StatusView struct {
	Tier          string
	Balance       float64
	BurnRate      float64
	Assignments   int
	EligibleCodes []string
	Matches       []catalog.ModelMatch
	Color         bool
}

// RenderStatus draws the TE OP-Field status dashboard to w.
func RenderStatus(w io.Writer, v StatusView) {
	p := NewPalette(v.Color)
	badge := p.Mint + "[● LIVE]" + p.Reset
	if v.Tier == "SIMULATED" {
		badge = p.Amber + "[◆ SIM]" + p.Reset
	}
	fmt.Fprintln(w, TopBorder(p, "COLABLLM // FIELD", badge))
	renderDeck(w, p, v)
	fmt.Fprintln(w, MidBorder(p, "HARDWARE PATCH"))
	renderHardware(w, p, v)
	fmt.Fprintln(w, MidBorder(p, "MODEL TAPE RACK"))
	renderModelRack(w, p, v.Matches)
	fmt.Fprintln(w, BottomBorder(p))
}

func renderDeck(w io.Writer, p Palette, v StatusView) {
	c := NewCanvas(21, 4)
	c.DrawAxis()
	c.DrawSine(2.5, 0.4, 0.85)
	waveLines := c.Lines()

	peakCode, peakVRAM, peakHours := bestGPUStats(v.EligibleCodes, v.Balance)
	unitRatio := v.Balance / 200.0
	right := []string{
		fmt.Sprintf("%sPLAN%s   %s%-12s%s", p.Slate, p.Reset, p.White+p.Bold, v.Tier, p.Reset),
		fmt.Sprintf("%sUNITS%s  %s%6.1f CU%s  %s", p.Slate, p.Reset, p.Amber, v.Balance, p.Reset, Bar(unitRatio, 8, p, p.Amber)),
		fmt.Sprintf("%sPEAK%s   %s%-4s%s · %d GB VRAM", p.Slate, p.Reset, p.Cyan+p.Bold, peakCode, p.Reset, peakVRAM),
		fmt.Sprintf("%sWINDOW%s %s%5.1f HR%s · %d ACTIVE", p.Slate, p.Reset, p.Mint, peakHours, p.Reset, maxInt(v.Assignments, 0)),
	}
	header := p.Orange + "OSC // SINE 2.5Hz" + p.Reset + strings.Repeat(" ", 27) + p.Slate + "│ " + p.Orange + "TELEMETRY" + p.Reset
	fmt.Fprintln(w, BoxRow(p, header))
	for i := 0; i < 4; i++ {
		left := p.Cyan + waveLines[i] + p.Reset
		fmt.Fprintln(w, BoxRow(p, PadRight(left, 44)+p.Slate+"│ "+p.Reset+right[i]))
	}
}

func bestGPUStats(codes []string, balance float64) (string, int, float64) {
	bestCode, bestVRAM, bestHours := "NONE", 0, 0.0
	for _, code := range codes {
		if g, ok := catalog.LookupGPU(code); ok && g.VRAMGB >= bestVRAM {
			bestCode, bestVRAM, bestHours = g.Code, g.VRAMGB, catalog.HoursRemaining(balance, g.CUPerHour)
		}
	}
	return bestCode, bestVRAM, bestHours
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func renderHardware(w io.Writer, p Palette, v StatusView) {
	if len(v.EligibleCodes) == 0 {
		fmt.Fprintln(w, BoxRow(p, p.Slate+"(no eligible GPUs reported)"+p.Reset))
		return
	}
	for _, code := range v.EligibleCodes {
		g, ok := catalog.LookupGPU(code)
		if !ok {
			fmt.Fprintln(w, BoxRow(p, fmt.Sprintf("%-4s  %s(unmapped GPU)%s", code, p.Slate, p.Reset)))
			continue
		}
		bar := Bar(float64(g.VRAMGB)/96.0, 10, p, p.Cyan)
		hrs := catalog.HoursRemaining(v.Balance, g.CUPerHour)
		row := fmt.Sprintf("%s%-4s%s  %-22s  %s %2dG/%3dG  %5.2f/h  %s%5.1f HR%s",
			p.Cyan+p.Bold, g.Code, p.Reset, shortGPUName(g.Name), bar, g.VRAMGB, g.RAMGB, g.CUPerHour, p.Mint, hrs, p.Reset)
		fmt.Fprintln(w, BoxRow(p, row))
	}
}

func shortGPUName(name string) string {
	s := strings.TrimPrefix(name, "NVIDIA ")
	if len(s) > 22 {
		return s[:22]
	}
	return s
}

func renderModelRack(w io.Writer, p Palette, matches []catalog.ModelMatch) {
	if len(matches) == 0 {
		fmt.Fprintln(w, BoxRow(p, p.Slate+"(no catalog models fit eligible GPUs)"+p.Reset))
		return
	}
	for i, m := range matches {
		bar := Bar(float64(m.Model.EstTokPerSec)/110.0, 6, p, p.Mint)
		row := fmt.Sprintf("%s%02d%s  %-24s %s%-4s%s %3dK %s %s%3dt/s%s  %s",
			p.Orange, i+1, p.Reset, trimStr(m.Model.ID, 24),
			p.Cyan, m.BestGPU.Code, p.Reset, m.Model.ContextK, bar, p.Mint, m.Model.EstTokPerSec, p.Reset, trimStr(m.Model.Engine, 16))
		fmt.Fprintln(w, BoxRow(p, row))
	}
}

func trimStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-1] + "…"
}

// RenderModels draws the TE model rack for either filtered GPU matches or all catalog models.
func RenderModels(w io.Writer, matches []catalog.ModelMatch, all []catalog.ModelSpec, color bool) {
	p := NewPalette(color)
	if len(matches) > 0 {
		fmt.Fprintln(w, TopBorder(p, "COLABLLM // MODEL RACK", "[FILTERED]"))
		renderModelRack(w, p, matches)
		fmt.Fprintln(w, BottomBorder(p))
		return
	}
	fmt.Fprintln(w, TopBorder(p, "COLABLLM // CATALOG", fmt.Sprintf("[%d MODELS]", len(all))))
	for i, m := range all {
		bar := Bar(float64(m.EstTokPerSec)/110.0, 6, p, p.Mint)
		row := fmt.Sprintf("%s%02d%s  %-24s %2dG/%3dG %3dK %s %s%3dt/s%s %s",
			p.Orange, i+1, p.Reset, trimStr(m.ID, 24), m.MinVRAMGB, m.MinTotalGB, m.ContextK, bar, p.Mint, m.EstTokPerSec, p.Reset, trimStr(m.Engine, 14))
		fmt.Fprintln(w, BoxRow(p, row))
	}
	fmt.Fprintln(w, BottomBorder(p))
}
