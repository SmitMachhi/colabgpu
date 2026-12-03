// screen.go renders the modular status tiles, GPUs, and runnable model list.
package ui

import (
	"fmt"
	"io"
	"sort"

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

// RenderStatus draws the retro-futuristic modular GPU and model screen to w.
func RenderStatus(w io.Writer, v StatusView) {
	p := NewPalette(v.Color)
	badge := p.Mint + "[LIVE]" + p.Reset
	if v.Tier == "SIMULATED" {
		badge = p.Amber + "[PREVIEW]" + p.Reset
	}
	left := p.Orange + "∿ " + p.White + p.Bold + "COLABLLM" + p.Reset

	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+PadRight(left, contentWidth-VisibleLen(badge))+badge)
	fmt.Fprintln(w)
	RenderTiles(w, p, buildSummaryTiles(p, v))
	fmt.Fprintln(w)
	fmt.Fprintln(w, Rule(p))
	fmt.Fprintln(w)
	renderGPUs(w, p, v)
	fmt.Fprintln(w)
	renderModelRows(w, p, v.Matches)
	fmt.Fprintln(w)
	fmt.Fprintln(w, Rule(p))
	if len(v.Matches) > 0 {
		fmt.Fprintf(w, "  %sNEXT%s  colabllm snippet %s --tool claude\n", p.Orange+p.Bold, p.Reset, v.Matches[0].Model.ID)
	}
	fmt.Fprintln(w)
}

func buildSummaryTiles(p Palette, v StatusView) []Tile {
	plan := catalog.DescribePlan(v.Tier, v.Balance)
	unitsSub := "free tier"
	if v.Balance > 0 {
		unitsSub = "included"
	}
	best, hasBest := strongestGPU(v.EligibleCodes)
	bestVal, bestSub := "NONE", "No GPU"
	timeVal, timeSub := "0.0 hrs", "no match"
	if hasBest {
		bestVal = trimStr(shortGPU(best.Name), 14)
		bestSub = fmt.Sprintf("%s · %d GB", best.Code, best.VRAMGB)
		timeVal = fmt.Sprintf("%.1f hrs", catalog.HoursRemaining(v.Balance, best.CUPerHour))
	}
	if v.Assignments > 0 {
		timeSub = fmt.Sprintf("%d running", v.Assignments)
	} else if len(v.Matches) > 0 {
		timeSub = fmt.Sprintf("%d tok/s max", v.Matches[0].Model.EstTokPerSec)
	}
	return []Tile{
		{p.Cyan, "YOUR PLAN", trimStr(plan.Name, 14), plan.Allowance},
		{p.Amber, "UNITS LEFT", fmt.Sprintf("%.1f CU", v.Balance), unitsSub},
		{p.Mint, "BEST GPU", bestVal, bestSub},
		{p.Orange, "RUN TIME", timeVal, timeSub},
	}
}

func shortGPU(name string) string {
	if name == "RTX PRO 6000 Blackwell" {
		return "RTX PRO 6000"
	}
	return name
}

func strongestGPU(codes []string) (catalog.GPU, bool) {
	var best catalog.GPU
	found := false
	for _, code := range codes {
		if g, ok := catalog.LookupGPU(code); ok && (!found || g.VRAMGB > best.VRAMGB) {
			best, found = g, true
		}
	}
	return best, found
}

func renderGPUs(w io.Writer, p Palette, v StatusView) {
	fmt.Fprintln(w, "  "+p.Orange+"INCLUDED GPUS"+p.Reset)
	if len(v.EligibleCodes) == 0 {
		fmt.Fprintln(w, "  "+p.Slate+"No GPUs found on this account."+p.Reset)
		return
	}
	var known []catalog.GPU
	var unknown []string
	for _, code := range v.EligibleCodes {
		if g, ok := catalog.LookupGPU(code); ok {
			known = append(known, g)
		} else {
			unknown = append(unknown, code)
		}
	}
	sort.SliceStable(known, func(i, j int) bool { return known[i].VRAMGB > known[j].VRAMGB })
	fmt.Fprintln(w, "  "+p.Slate+"CODE  NAME                    VRAM                UNITS/HR   TIME LEFT"+p.Reset)
	for _, g := range known {
		bar := MiniBar(float64(g.VRAMGB)/96.0, 10, p, p.Cyan)
		hrs := catalog.HoursRemaining(v.Balance, g.CUPerHour)
		fmt.Fprintf(w, "  %s%-4s%s  %-22s  %s  %2d GB   %5.2f CU   %s%5.1f hrs%s\n",
			p.Cyan+p.Bold, g.Code, p.Reset, trimStr(g.Name, 22), bar, g.VRAMGB, g.CUPerHour, p.Mint, hrs, p.Reset)
	}
	for _, code := range unknown {
		fmt.Fprintf(w, "  %-4s  %sUnknown GPU%s\n", code, p.Slate, p.Reset)
	}
}

func renderModelRows(w io.Writer, p Palette, matches []catalog.ModelMatch) {
	fmt.Fprintln(w, "  "+p.Orange+"MODELS"+p.Reset)
	if len(matches) == 0 {
		fmt.Fprintln(w, "  "+p.Slate+"No models fit the available GPUs."+p.Reset)
		return
	}
	fmt.Fprintln(w, "    "+p.Slate+"MODEL                       GPU   CONTEXT  SPEED      RUNNER"+p.Reset)
	for i, m := range matches {
		prefix, nameColor, suffix := "  ", p.White, ""
		if i == 0 {
			prefix = p.Orange + "▸ " + p.Reset
			nameColor = p.White + p.Bold
			suffix = p.Slate + "  (top pick)" + p.Reset
		}
		fmt.Fprintf(w, "  %s%s%-26s%s  %s%-4s%s  %4dK    %s%3d tok/s%s  %-9s%s\n",
			prefix, nameColor, m.Model.ID, p.Reset,
			p.Cyan, m.BestGPU.Code, p.Reset, m.Model.ContextK,
			p.Mint, m.Model.EstTokPerSec, p.Reset, m.Model.Engine, suffix)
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
	fmt.Fprintln(w)
	if len(matches) > 0 {
		fmt.Fprintf(w, "  %s∿ %sCOLABLLM · MODELS%s  %s[FILTERED]%s\n", p.Orange, p.White+p.Bold, p.Reset, p.Amber, p.Reset)
		fmt.Fprintln(w, Rule(p))
		renderModelRows(w, p, matches)
		fmt.Fprintln(w, Rule(p))
		return
	}
	fmt.Fprintf(w, "  %s∿ %sCOLABLLM · ALL MODELS%s  %s[%d TOTAL]%s\n", p.Orange, p.White+p.Bold, p.Reset, p.Slate, len(all), p.Reset)
	fmt.Fprintln(w, Rule(p))
	fmt.Fprintln(w, "  "+p.Slate+"MODEL                       VRAM/RAM  CONTEXT  SPEED      RUNNER"+p.Reset)
	for _, m := range all {
		fmt.Fprintf(w, "  %-26s  %2dG/%3dG  %4dK    %s%3d tok/s%s  %s\n",
			m.ID, m.MinVRAMGB, m.MinTotalGB, m.ContextK, p.Mint, m.EstTokPerSec, p.Reset, m.Engine)
	}
	fmt.Fprintln(w, Rule(p))
}
