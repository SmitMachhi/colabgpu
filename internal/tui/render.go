// render.go draws the calm 3-step wizard screens and compact status view with single-write frames.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

type ComputeSummary struct {
	TierLabel      string
	RawTier        string
	CCU            *colab.CCUInfo
	CCUError       string
	ActiveRuntimes int
	Running        []colab.RunningRuntime
	Specs          []colab.UnlockedSpec
	EligibleGPUs   []string
	SelectedGPU    string
	Categories     []string
	ActiveCategory int
	Warm           *colab.ProxyInfo
}

// RenderStepGPU draws Step 1 of 3: resume running models, reuse running GPUs, Auto, or pick a GPU.
func RenderStepGPU(w io.Writer, sum ComputeSummary, cursor int, notice string, busy map[string]bool) {
	var b bytes.Buffer
	writeHeader(&b, sum)
	writeRunning(&b, sum.Running)
	fmt.Fprint(&b, "\n  Step 1 of 3 — Pick compute or resume running session\n\n")
	if notice != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", truncName(notice, 74))
	}
	for i, c := range BuildStep1Choices(sum) {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, formatStep1Row(sum, c, busy))
	}
	fmt.Fprint(&b, "\n  Up/Down · Enter · Esc quit\n")
	flushInteractiveFrame(w, b.String())
}

func formatStep1Row(sum ComputeSummary, c Step1Choice, busy map[string]bool) string {
	switch c.Kind {
	case "resume":
		return fmt.Sprintf("\x1b[32m●\x1b[0m Resume %-6s · %s", c.GPU, truncName(c.Model, 34))
	case "reuse":
		return fmt.Sprintf("\x1b[33m◐\x1b[0m Reuse %-7s (running — pick model)", c.GPU)
	case "auto":
		return "Auto (best available GPU)"
	default:
		hi, vram, tag := "", "", ""
		if hasHighMem(sum.Specs, c.GPU) {
			hi = " High-RAM"
		}
		if gb := catalog.ChipVRAMGB(c.GPU); gb > 0 {
			vram = fmt.Sprintf("  (%d GB VRAM)", gb)
		}
		if busy[c.GPU] {
			tag = "  \x1b[33m(busy)\x1b[0m"
		}
		return fmt.Sprintf("%-16s%s%s", c.GPU+hi, vram, tag)
	}
}

// RenderStepModel draws Step 2 of 3: [Enter Manually] + up to 4 live models (max 5 visible rows).
func RenderStepModel(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, searchLabel, notice string, cursor int) {
	var b bytes.Buffer
	gpuHdr, gradeGPU := gpuHeader(sum)
	fmt.Fprintf(&b, "\n  colabllm · %s\n", gpuHdr)
	fmt.Fprint(&b, "  Step 2 of 3 — Pick a model\n\n")
	if notice != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", truncName(notice, 74))
	}
	if searchLabel != "" {
		fmt.Fprintf(&b, "  \x1b[36mSearch:\x1b[0m %q  \x1b[2m(%d found · Tab for categories)\x1b[0m\n\n", searchLabel, len(fits))
	} else if len(sum.Categories) > 0 {
		fmt.Fprintf(&b, "  %s\n\n", FormatCategoryTabs(sum.Categories, sum.ActiveCategory, cursor-1, len(fits)))
	}
	start, end := step2Window(1+len(fits), cursor, 5)
	for idx := start; idx < end; idx++ {
		ptr := "  "
		if idx == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		if idx == 0 {
			fmt.Fprintf(&b, "  %s\x1b[36m[Enter Manually]\x1b[0m  Paste HF GGUF URL, org/repo, or search\n", ptr)
			continue
		}
		formatModelRow(&b, ptr, gradeGPU, fits[idx-1])
	}
	if len(fits) == 0 && searchLabel != "" {
		fmt.Fprintf(&b, "  No GGUF models matched %q.\n", searchLabel)
	}
	fmt.Fprint(&b, "\n  Up/Down · Tab category · Enter select · Left back · Esc quit\n")
	flushInteractiveFrame(w, b.String())
}

// RenderScreen draws compact non-interactive `colabllm status` output capped to 5 models.
func RenderScreen(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, query string, cursor int, interactive bool) {
	writeHeader(w, sum)
	writeRunning(w, sum.Running)
	if len(sum.Running) > 0 {
		fmt.Fprintln(w)
	}
	if len(sum.EligibleGPUs) > 0 {
		fmt.Fprintf(w, "  Available GPUs: %s\n", strings.Join(sum.EligibleGPUs, ", "))
	}
	fmt.Fprintln(w)
	win, _ := visibleWindow(fits, 0, 5)
	if len(win) == 0 {
		fmt.Fprintln(w, "  No matching GGUF LLMs found.")
	} else {
		for _, f := range win {
			formatModelRow(w, "  ", sum.SelectedGPU, f)
		}
	}
	fmt.Fprintln(w, `  Run "colabllm" for the 3-step interactive setup, or "colabllm <hf-repo> --serve".`)
}

// RenderDeployed draws Step 3 of 3: live PQC HTTPS credentials + 5-action menu.
func RenderDeployed(w io.Writer, info colab.ProxyInfo, cursor int, openCodeNote, envCmd string) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "\n  colabllm · %s on %s\n", info.Model, info.GPU)
	pqc := info.PQCGroup
	if pqc == "" {
		pqc = "TLS 1.3"
	}
	fmt.Fprintf(&b, "  Step 3 of 3 — Ready (TLS 1.3 · %s · ECDSA P-384)\n\n", pqc)
	fmt.Fprintf(&b, "  Base URL:  %s\n  API Key:   %s\n  CA Cert:   %s\n  Guard:     Auto-stop after 30m idle / 2h max\n", info.BaseURL, info.APIKey, info.CACertPath)
	if info.LastTPS > 0 {
		fmt.Fprintf(&b, "  Speed:     %s\n", FormatTPSBar(info.LastTPS))
	}
	if cost := FormatCostLine(info.Balance, info.BurnRate); cost != "" {
		fmt.Fprintf(&b, "  Cost:      %s\n", cost)
	}
	fmt.Fprintln(&b)
	if openCodeNote != "" {
		fmt.Fprintf(&b, "  OpenCode saved: %s\n  Trust CA: %s\n  Run: opencode -> /models -> colabllm\n\n", openCodeNote, envCmd)
	}
	opts := []string{"Connect OpenCode (auto-writes config)", "Chat right here", "Switch model on this GPU", "Close app & keep GPU warm", "Stop & delete GPU"}
	for i, lbl := range opts {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  Up/Down · Enter · Esc keep warm · Ctrl+C delete GPU\n")
	flushInteractiveFrame(w, b.String())
}

func writeHeader(w io.Writer, sum ComputeSummary) {
	tier := sum.TierLabel
	if tier == "" {
		tier = sum.RawTier
	}
	cu := "CU unknown"
	if sum.CCU != nil {
		cu = fmt.Sprintf("%.1f CU", sum.CCU.CurrentBalance)
		if sum.CCU.ConsumptionRateHourly > 0 {
			cu += fmt.Sprintf(" · %.1f/hr", sum.CCU.ConsumptionRateHourly)
		}
	} else if sum.CCUError != "" {
		cu = "CU err"
	}
	fmt.Fprintf(w, "\n  colabllm · %s · %s\n", tier, cu)
}

func formatModelRow(w io.Writer, ptr, gpu string, f catalog.ModelFit) {
	badge, fitText := formatFitCell(f, gpu)
	if f.Model.Gated {
		fitText += " \x1b[33m[gated]\x1b[0m"
	}
	fmt.Fprintf(w, "  %s%s %-34s %6s  %s\n", ptr, badge, truncName(f.Model.ID, 34), FormatBytesGB(f.Model.Q4Bytes), fitText)
}
