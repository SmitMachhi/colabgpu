// hf.go renders ranked Hugging Face models and the interactive Best->Worst picker.
package ui

import (
	"fmt"
	"io"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

// HFModelRow holds one formatted Hugging Face model row.
type HFModelRow struct {
	ID, GPU, Size, Format, Fit string
	EstTPS                     int
}

// PickerItem holds one ranked selectable model row for `colabllm pick`.
type PickerItem struct {
	ID, GPU, Size, Format, Fit, Hours string
	EstTPS                            int
}

// renderHFSection draws the Hugging Face discovery list inside the status frame.
func renderHFSection(w io.Writer, p palette, rows []HFModelRow, query, errMsg string) {
	title := "HUGGING FACE (BEST -> WORST)"
	if query != "" {
		title = "HUGGING FACE · " + query
	}
	fmt.Fprintln(w, "  "+p.Orange+title+p.Reset)
	if errMsg != "" {
		fmt.Fprintln(w, "  "+p.Amber+errMsg+p.Reset)
		return
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "  "+p.Slate+"No trending Hugging Face models fit your GPUs."+p.Reset)
		return
	}
	fmt.Fprintln(w, "    "+p.Slate+"MODEL                              GPU   SIZE      EST SPEED   FIT"+p.Reset)
	for i, r := range rows {
		prefix, nameColor := "  ", p.White
		if i == 0 {
			prefix, nameColor = p.Orange+"▸ "+p.Reset, p.White+p.Bold
		}
		fitColor := p.Mint
		if r.Fit != "GPU" {
			fitColor = p.Amber
		}
		fmt.Fprintf(w, "  %s%s%-33s%s  %s%-4s%s  %8s  %s~%3d tok/s%s  %s%s%s\n",
			prefix, nameColor, trimStr(r.ID, 33), p.Reset,
			p.Cyan, r.GPU, p.Reset, r.Size, p.Mint, r.EstTPS, p.Reset, fitColor, r.Fit, p.Reset)
	}
}

// RenderPicker draws the ranked interactive model picker matched to the user's GPUs.
func RenderPicker(w io.Writer, tier string, balance float64, gpus []string, items []PickerItem, note string, color bool) {
	p := newPalette(color)
	badge := p.Mint + "[LIVE]" + p.Reset
	if tier == "SIMULATED" {
		badge = p.Amber + "[PREVIEW]" + p.Reset
	}
	plan := catalog.DescribePlan(tier, balance)
	left := p.Orange + "∿ " + p.White + p.Bold + "COLABLLM" + p.Reset
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+padRight(left, contentWidth-visibleLen(badge))+badge)
	if tier != "SIMULATED" && balance <= 0 {
		fmt.Fprintf(w, "  %sPlan:%s %s  ·  %sGPUs:%s %s\n",
			p.Slate, p.Reset, plan.Name, p.Cyan, p.Reset, strings.Join(gpus, ", "))
	} else {
		fmt.Fprintf(w, "  %sPlan:%s %s  ·  %s%.1f CU%s  ·  %sGPUs:%s %s\n",
			p.Slate, p.Reset, plan.Name, p.Amber, balance, p.Reset, p.Cyan, p.Reset, strings.Join(gpus, ", "))
	}
	fmt.Fprintln(w, rule(p))
	fmt.Fprintln(w, "  "+p.Orange+"PICK A MODEL (BEST -> WORST FOR YOUR GPUS)"+p.Reset)
	if len(items) == 0 {
		fmt.Fprintln(w, "  "+p.Slate+"No models fit the available GPUs."+p.Reset)
		fmt.Fprintln(w, rule(p))
		return
	}
	fmt.Fprintln(w, "       "+p.Slate+"MODEL                           GPU   SIZE      EST SPEED   HOURS"+p.Reset)
	for i, it := range items {
		prefix, nameColor := "  ", p.White
		if i == 0 {
			prefix, nameColor = p.Orange+"▸ "+p.Reset, p.White+p.Bold
		}
		fmt.Fprintf(w, "  %s%s%02d%s %s%-30s%s  %s%-4s%s  %8s  %s~%3d tok/s%s  %s%8s%s\n",
			prefix, p.Slate, i+1, p.Reset, nameColor, trimStr(it.ID, 30), p.Reset,
			p.Cyan, it.GPU, p.Reset, it.Size, p.Mint, it.EstTPS, p.Reset, p.Slate, it.Hours, p.Reset)
	}
	if note != "" {
		fmt.Fprintln(w, "  "+p.Slate+note+p.Reset)
	}
	fmt.Fprintln(w, rule(p))
}
