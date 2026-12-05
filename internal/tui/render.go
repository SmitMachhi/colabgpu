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
	Warm           *colab.ProxyInfo
}

// RenderStepGPU draws Step 1 of 3: live running compute/models plus available GPU choice.
func RenderStepGPU(w io.Writer, sum ComputeSummary, cursor int, notice string, busy map[string]bool) {
	var b bytes.Buffer
	writeHeader(&b, sum)
	writeRunning(&b, sum.Running)
	fmt.Fprint(&b, "\n  Step 1 of 3 — Pick available compute\n\n")
	if notice != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", truncName(notice, 74))
	}
	for i, g := range sum.EligibleGPUs {
		ptr, hi, vram, tag := "  ", "", "", ""
		if i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		if hasHighMem(sum.Specs, g) {
			hi = " High-RAM"
		}
		if gb := catalog.ChipVRAMGB(g); gb > 0 {
			vram = fmt.Sprintf("  (%d GB VRAM)", gb)
		}
		if busy[g] {
			tag = "  \x1b[33m(busy)\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%-16s%s%s\n", ptr, g+hi, vram, tag)
	}
	fmt.Fprint(&b, "\n  Up/Down · Enter · Esc quit\n")
	flushInteractiveFrame(w, b.String())
}

// RenderStepModel draws Step 2 of 3: pick from top 5 models or type/paste a HF URL.
func RenderStepModel(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, query, notice string, cursor int) {
	var b bytes.Buffer
	hi := ""
	if hasHighMem(sum.Specs, sum.SelectedGPU) {
		hi = " High-RAM"
	}
	fmt.Fprintf(&b, "\n  colabllm · %s%s\n", sum.SelectedGPU, hi)
	fmt.Fprint(&b, "  Step 2 of 3 — Pick a model (or type/paste a Hugging Face link)\n\n")
	if notice != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", truncName(notice, 74))
	}
	fmt.Fprintf(&b, "  > %s_\n\n", query)
	win, relCursor := visibleWindow(fits, cursor, 5)
	writeModels(&b, sum.SelectedGPU, win, query, relCursor, true)
	fmt.Fprint(&b, "\n  Up/Down · Type/Paste HF · Enter · Left back · Esc quit\n")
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

// RenderDeployed draws Step 3 of 3: live PQC HTTPS credentials + 3-action menu.
func RenderDeployed(w io.Writer, info colab.ProxyInfo, cursor int, openCodeNote, envCmd string) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "\n  colabllm · %s on %s\n", info.Model, info.GPU)
	pqc := info.PQCGroup
	if pqc == "" {
		pqc = "TLS 1.3"
	}
	fmt.Fprintf(&b, "  Step 3 of 3 — Ready (Post-Quantum TLS 1.3 · %s)\n\n", pqc)
	fmt.Fprintf(&b, "  Base URL:  %s\n  API Key:   %s\n  CA Cert:   %s\n\n", info.BaseURL, info.APIKey, info.CACertPath)
	if openCodeNote != "" {
		fmt.Fprintf(&b, "  OpenCode saved: %s\n  Trust CA: %s\n  Run: opencode -> /models -> colabllm\n\n", openCodeNote, envCmd)
	}
	opts := []string{"Connect OpenCode (auto-writes config)", "Chat right here", "Stop & free GPU"}
	for i, lbl := range opts {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  Up/Down · Enter · Esc stops API & frees GPU\n")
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
	} else if sum.CCUError != "" {
		cu = "CU err"
	}
	fmt.Fprintf(w, "\n  colabllm · %s · %s\n", tier, cu)
}

func writeRunning(w io.Writer, running []colab.RunningRuntime) {
	if len(running) == 0 {
		return
	}
	fmt.Fprint(w, "\n  Running now\n")
	limit := len(running)
	if limit > 5 {
		limit = 5
	}
	for _, r := range running[:limit] {
		gpu := r.GPU
		if r.Shape == "SHAPE_HIGHMEM" {
			gpu += " High-RAM"
		}
		state := "\x1b[33m◐\x1b[0m no AI model serving"
		if len(r.Models) > 0 {
			state = "\x1b[32m●\x1b[0m " + truncName(strings.Join(r.Models, ", "), 38)
		}
		if r.BaseURL != "" {
			state += " (" + r.BaseURL + ")"
		}
		fmt.Fprintf(w, "    %-14s %s\n", gpu, state)
	}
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
		sz := FormatBytesGB(f.Model.Q4Bytes)
		fmt.Fprintf(w, "  %s%s %-34s %6s  %s\n", ptr, badge, truncName(f.Model.ID, 34), sz, fitText)
	}
}
