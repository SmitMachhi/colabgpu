// screen.go renders the status dashboard and runnable model list.
package ui

import (
	"fmt"
	"io"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

// StatusView carries all account, GPU, and model data rendered on status.
type StatusView struct {
	Tier          string
	Balance       float64
	BurnRate      float64
	Assignments   int
	EligibleCodes []string
	Matches       []catalog.ModelMatch
	Color         bool
}

// RenderStatus draws the Colab GPU and model status dashboard to w.
func RenderStatus(w io.Writer, v StatusView) {
	p := NewPalette(v.Color)
	badge := p.Mint + "[LIVE]" + p.Reset
	if v.Tier == "SIMULATED" {
		badge = p.Amber + "[PREVIEW]" + p.Reset
	}
	fmt.Fprintln(w, TopBorder(p, "COLABLLM", badge))
	renderDeck(w, p, v)
	fmt.Fprintln(w, MidBorder(p, "GPUS"))
	renderHardware(w, p, v)
	fmt.Fprintln(w, MidBorder(p, "MODELS"))
	renderModelRack(w, p, v.Matches)
	fmt.Fprintln(w, BottomBorder(p))
}

func renderDeck(w io.Writer, p Palette, v StatusView) {
	peakCode, peakVRAM, peakRAM, peakHours := bestGPUStats(v.EligibleCodes, v.Balance)
	c := NewCanvas(42, 4)
	c.DrawAxis()

	waveColor, leftLabel := p.Cyan, "NO GPU"
	if v.Balance <= 0 || peakVRAM == 0 {
		c.DrawSine(0, 0, 0)
		waveColor = p.Slate
	} else {
		c.DrawSine(1.0+(float64(peakVRAM)/96.0)*2.0, 0.4, 0.85)
		leftLabel = fmt.Sprintf("%s · %d GB VRAM · %d GB RAM", peakCode, peakVRAM, peakRAM)
	}
	planLabel := v.Tier
	if planLabel == "SIMULATED" {
		planLabel = "PREVIEW"
	}
	hoursStr := fmt.Sprintf("%sHOURS%s  %s%5.1f hrs left%s", p.Slate, p.Reset, p.Mint, peakHours, p.Reset)
	if v.Assignments > 0 {
		hoursStr = fmt.Sprintf("%sHOURS%s  %s%5.1f hrs%s · %d running", p.Slate, p.Reset, p.Mint, peakHours, p.Reset, v.Assignments)
	}
	right := []string{
		fmt.Sprintf("%sPLAN%s   %s%-12s%s", p.Slate, p.Reset, p.White+p.Bold, planLabel, p.Reset),
		fmt.Sprintf("%sUNITS%s  %s%6.1f CU%s  %s", p.Slate, p.Reset, p.Amber, v.Balance, p.Reset, Bar(v.Balance/unitScale(v.Balance), 8, p, p.Amber)),
		fmt.Sprintf("%sBEST%s   %s%s%s · %d GB VRAM", p.Slate, p.Reset, p.Cyan+p.Bold, peakCode, p.Reset, peakVRAM),
		hoursStr,
	}
	fmt.Fprintln(w, BoxRow(p, PadRight(p.Orange+leftLabel+p.Reset, 44)+p.Slate+"│ "+p.Orange+"ACCOUNT"+p.Reset))
	for i, line := range c.Lines() {
		fmt.Fprintln(w, BoxRow(p, PadRight(waveColor+line+p.Reset, 44)+p.Slate+"│ "+p.Reset+right[i]))
	}
}

func unitScale(balance float64) float64 {
	if balance <= 200 {
		return 200.0
	}
	if balance <= 1000 {
		return 1000.0
	}
	return 2000.0
}

func bestGPUStats(codes []string, balance float64) (string, int, int, float64) {
	bestCode, bestVRAM, bestRAM, bestHours := "NONE", 0, 0, 0.0
	for _, code := range codes {
		if g, ok := catalog.LookupGPU(code); ok && g.VRAMGB >= bestVRAM {
			bestCode, bestVRAM, bestRAM = g.Code, g.VRAMGB, g.RAMGB
			bestHours = catalog.HoursRemaining(balance, g.CUPerHour)
		}
	}
	return bestCode, bestVRAM, bestRAM, bestHours
}

func renderHardware(w io.Writer, p Palette, v StatusView) {
	if len(v.EligibleCodes) == 0 {
		fmt.Fprintln(w, BoxRow(p, p.Slate+"No GPUs found on this account."+p.Reset))
		return
	}
	fmt.Fprintln(w, BoxRow(p, p.Slate+"GPU   NAME                    VRAM         SIZE    COST      TIME LEFT"+p.Reset))
	for _, code := range v.EligibleCodes {
		g, ok := catalog.LookupGPU(code)
		if !ok {
			fmt.Fprintln(w, BoxRow(p, fmt.Sprintf("%-4s  %sUnknown GPU%s", code, p.Slate, p.Reset)))
			continue
		}
		bar := Bar(float64(g.VRAMGB)/96.0, 10, p, p.Cyan)
		hrs := catalog.HoursRemaining(v.Balance, g.CUPerHour)
		row := fmt.Sprintf("%s%-4s%s  %-22s  %s  %2d GB   %5.2f/hr  %s%5.1f hrs%s",
			p.Cyan+p.Bold, g.Code, p.Reset, trimStr(g.Name, 22), bar, g.VRAMGB, g.CUPerHour, p.Mint, hrs, p.Reset)
		fmt.Fprintln(w, BoxRow(p, row))
	}
}

func renderModelRack(w io.Writer, p Palette, matches []catalog.ModelMatch) {
	if len(matches) == 0 {
		fmt.Fprintln(w, BoxRow(p, p.Slate+"No models fit the available GPUs."+p.Reset))
		return
	}
	fmt.Fprintln(w, BoxRow(p, p.Slate+"#   MODEL                       GPU   CTX   SPEED          RUNNER"+p.Reset))
	for i, m := range matches {
		bar := Bar(float64(m.Model.EstTokPerSec)/110.0, 6, p, p.Mint)
		row := fmt.Sprintf("%s%02d%s  %-26s  %s%-4s%s  %3dK  %s %s%3dt/s%s  %s",
			p.Orange, i+1, p.Reset, m.Model.ID,
			p.Cyan, m.BestGPU.Code, p.Reset, m.Model.ContextK, bar, p.Mint, m.Model.EstTokPerSec, p.Reset, m.Model.Engine)
		fmt.Fprintln(w, BoxRow(p, row))
	}
}

func trimStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-1] + "…"
}

// RenderModels draws the model list for filtered GPU matches or all catalog models.
func RenderModels(w io.Writer, matches []catalog.ModelMatch, all []catalog.ModelSpec, color bool) {
	p := NewPalette(color)
	if len(matches) > 0 {
		fmt.Fprintln(w, TopBorder(p, "COLABLLM · MODELS", "[FILTERED]"))
		renderModelRack(w, p, matches)
		fmt.Fprintln(w, BottomBorder(p))
		return
	}
	fmt.Fprintln(w, TopBorder(p, "COLABLLM · MODELS", fmt.Sprintf("[%d TOTAL]", len(all))))
	fmt.Fprintln(w, BoxRow(p, p.Slate+"#   MODEL                       VRAM/RAM  CTX   SPEED          RUNNER"+p.Reset))
	for i, m := range all {
		bar := Bar(float64(m.EstTokPerSec)/110.0, 6, p, p.Mint)
		row := fmt.Sprintf("%s%02d%s  %-26s  %2dG/%3dG  %3dK  %s %s%3dt/s%s  %s",
			p.Orange, i+1, p.Reset, m.ID, m.MinVRAMGB, m.MinTotalGB, m.ContextK, bar, p.Mint, m.EstTokPerSec, p.Reset, m.Engine)
		fmt.Fprintln(w, BoxRow(p, row))
	}
	fmt.Fprintln(w, BottomBorder(p))
}
