// render.go draws the calm 3-step wizard screens and compact status view with single-write frames.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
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
	fmt.Fprint(&b, "\n  \x1b[2mStep 1 of 3 — Pick compute or resume running session\x1b[0m\n\n")
	if notice != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", truncName(notice, 74))
	}
	maxVRAM := maxEligibleVRAM(sum.EligibleGPUs)
	for i, c := range BuildStep1Choices(sum) {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, formatStep1Row(sum, c, busy, maxVRAM))
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc quit\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func formatStep1Row(sum ComputeSummary, c Step1Choice, busy map[string]bool, maxVRAM int) string {
	name := catalog.ChipDisplayName(c.GPU)
	switch c.Kind {
	case "resume":
		return fmt.Sprintf("\x1b[32m●\x1b[0m Resume %-12s · %s", name, truncName(c.Model, 34))
	case "reuse":
		return fmt.Sprintf("\x1b[33m◐\x1b[0m Reuse %-12s (running — pick model)", name)
	case "auto":
		return "Auto (best available GPU)"
	default:
		hi, bar, tag := "", "", ""
		if hasHighMem(sum.Specs, c.GPU) {
			hi = " High-RAM"
		}
		if gb := catalog.ChipVRAMGB(c.GPU); gb > 0 {
			bar = formatGPUCapacityBar(gb, maxVRAM)
		}
		if busy[c.GPU] {
			tag = "  \x1b[33m(busy)\x1b[0m"
		}
		return fmt.Sprintf("%-22s %s%s", name+hi, bar, tag)
	}
}

// RenderScreen draws compact non-interactive `colabgpu status` output capped to 5 models.
func RenderScreen(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, query string, cursor int, interactive bool) {
	writeHeader(w, sum)
	writeRunning(w, sum.Running)
	if len(sum.Running) > 0 {
		fmt.Fprintln(w)
	}
	if len(sum.EligibleGPUs) > 0 {
		names := make([]string, len(sum.EligibleGPUs))
		for i, g := range sum.EligibleGPUs {
			names[i] = catalog.ChipDisplayName(g)
		}
		fmt.Fprintf(w, "  Available GPUs: %s\n", strings.Join(names, ", "))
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
	fmt.Fprintln(w, `  Run "colabgpu" for the 3-step interactive setup, or "colabgpu <hf-repo> --serve".`)
}

// RenderDeployed draws Step 3 of 3: hairline credential card + 5-action menu.
func RenderDeployed(w io.Writer, info colab.ProxyInfo, cursor int, openCodeNote, envCmd string) {
	var b bytes.Buffer
	b.WriteByte('\n')
	pqc := info.PQCGroup
	if pqc == "" {
		pqc = "TLS 1.3"
	}
	lines := []string{
		"Base URL:  " + info.BaseURL,
		"API Key:   " + info.APIKey,
		"CA Cert:   " + info.CACertPath,
		fmt.Sprintf("TLS:       TLS 1.3 · %s · ECDSA P-384 · 30m idle / 2h max", pqc),
	}
	if info.ContextSize > 0 {
		lines = append(lines, fmt.Sprintf("Context:   %d tokens (auto-adjusted)", info.ContextSize))
	}
	if info.LastTPS > 0 {
		sp := formatSparkline(info.TPSHistory)
		if sp != "" {
			sp += " "
		}
		lines = append(lines, "Speed:     "+sp+formatTPSBar(info.LastTPS))
	}
	if cost := formatCUFuel(info.Balance, info.BurnRate); cost != "" {
		lines = append(lines, "Cost:      "+cost)
	}
	writeCardBox(&b, fmt.Sprintf("%s · %s", truncName(info.Model, 44), catalog.ChipDisplayName(info.GPU)), lines)
	b.WriteByte('\n')
	opt0 := "Connect & launch pi agent (vanilla)"
	if msg, ok := strings.CutPrefix(openCodeNote, "install:pi|"); ok {
		fmt.Fprintf(&b, "  Connected: %s\n  Trust CA:  %s\n  Press Enter again to install pi now (pi.dev)\n\n", msg, envCmd)
		opt0 = "Install & launch pi agent now"
	} else if openCodeNote != "" {
		modelID, _, _ := strings.Cut(strings.TrimSpace(info.Model), ":")
		fmt.Fprintf(&b, "  Connected: %s\n  Trust CA:  %s\n  Run: pi --no-extensions --no-skills --no-prompt-templates --provider colabgpu --model %s\n\n", openCodeNote, envCmd, modelID)
	}
	opts := []string{opt0, "Chat right here", "Switch model on this GPU", "Close app & keep GPU warm", "Stop & delete GPU"}
	for i, lbl := range opts {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc keep warm · Ctrl+C delete GPU\x1b[0m\n")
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
	fmt.Fprintf(w, "\n  colabgpu · %s · %s\n", tier, cu)
}

func formatModelRow(w io.Writer, ptr, gpu string, f catalog.ModelFit) {
	badge, fitText := formatFitCell(f, gpu)
	if f.Model.Gated {
		fitText += " \x1b[33m[gated]\x1b[0m"
	}
	fmt.Fprintf(w, "  %s%s %-34s %6s  %s\n", ptr, badge, truncName(f.Model.ID, 34), formatBytesGB(f.Model.Q4Bytes), fitText)
}
