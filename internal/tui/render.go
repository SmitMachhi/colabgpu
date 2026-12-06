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
	win, rel := visibleChoices(BuildStep1Choices(sum), cursor, 5)
	for i, c := range win {
		ptr := "  "
		if i == rel {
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

// RenderStepModel draws Step 2 of 3: pick from top 5 models or type/paste a HF URL.
func RenderStepModel(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, query, notice string, cursor int) {
	var b bytes.Buffer
	gpuHdr, gradeGPU := sum.SelectedGPU, sum.SelectedGPU
	if strings.EqualFold(gpuHdr, "auto") {
		gpuHdr = "Auto (best available GPU)"
		if len(sum.EligibleGPUs) > 0 {
			gradeGPU = sum.EligibleGPUs[0]
		}
	} else if hasHighMem(sum.Specs, gpuHdr) {
		gpuHdr += " High-RAM"
	}
	fmt.Fprintf(&b, "\n  colabllm · %s\n", gpuHdr)
	fmt.Fprint(&b, "  Step 2 of 3 — Pick a model (or type/paste a Hugging Face link)\n\n")
	if notice != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", truncName(notice, 74))
	}
	if len(sum.Categories) > 0 && strings.TrimSpace(query) == "" {
		fmt.Fprintf(&b, "  %s\n\n", FormatCategoryTabs(sum.Categories, sum.ActiveCategory, cursor, len(fits)))
	}
	fmt.Fprintf(&b, "  > %s_\n\n", query)
	win, relCursor := visibleWindow(fits, cursor, 5)
	writeModels(&b, gradeGPU, win, query, relCursor, true)
	fmt.Fprint(&b, "\n  Up/Down · Tab category · Type/Paste HF · Enter · Left back · Esc quit\n")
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
	writeModels(w, sum.SelectedGPU, win, query, 0, false)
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

func flushInteractiveFrame(w io.Writer, body string) {
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	var frame bytes.Buffer
	frame.WriteString("\x1b[?2026h\x1b[H")
	for _, line := range lines {
		frame.WriteString(line)
		frame.WriteString("\x1b[K\n")
	}
	frame.WriteString("\x1b[J\x1b[?2026l")
	_, _ = w.Write(frame.Bytes())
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

func writeModels(w io.Writer, gpu string, fits []catalog.ModelFit, query string, cursor int, interactive bool) {
	if len(fits) == 0 {
		if interactive && query != "" {
			fmt.Fprintf(w, "  Press Enter to fetch %q live from Hugging Face\n", query)
		} else {
			fmt.Fprintln(w, "  No matching GGUF LLMs found.")
		}
		return
	}
	for i, f := range fits {
		ptr := "  "
		if interactive && i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		badge, fitText := formatFitCell(f, gpu)
		if f.Model.Gated {
			fitText += " \x1b[33m[gated]\x1b[0m"
		}
		sz := FormatBytesGB(f.Model.Q4Bytes)
		fmt.Fprintf(w, "  %s%s %-34s %6s  %s\n", ptr, badge, truncName(f.Model.ID, 34), sz, fitText)
	}
}
