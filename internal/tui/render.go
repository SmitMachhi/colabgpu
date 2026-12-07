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
			ptr = "\x1b[1;36m> \x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, formatStep1Row(sum, c, busy, maxVRAM, i == cursor))
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc quit\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func formatStep1Row(sum ComputeSummary, c Step1Choice, busy map[string]bool, maxVRAM int, selected bool) string {
	name := catalog.ChipDisplayName(c.GPU)
	switch c.Kind {
	case "resume":
		lbl := fmt.Sprintf("Resume %-12s · %s", name, truncName(c.Model, 34))
		if selected {
			lbl = "\x1b[1m" + lbl + "\x1b[0m"
		}
		return "\x1b[32m●\x1b[0m " + lbl
	case "reuse":
		lbl := fmt.Sprintf("Reuse %-12s \x1b[2m(running — pick model)\x1b[0m", name)
		if selected {
			lbl = fmt.Sprintf("\x1b[1mReuse %-12s\x1b[0m \x1b[2m(running — pick model)\x1b[0m", name)
		}
		return "\x1b[33m◐\x1b[0m " + lbl
	case "auto":
		if selected {
			return "\x1b[1mAuto (best available GPU)\x1b[0m"
		}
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
		lbl := fmt.Sprintf("%-22s", name+hi)
		if selected {
			lbl = "\x1b[1m" + lbl + "\x1b[0m"
		}
		return fmt.Sprintf("%s %s%s", lbl, bar, tag)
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
		fmt.Fprintf(w, "  \x1b[2mAvailable GPUs:\x1b[0m %s\n", strings.Join(names, ", "))
	}
	fmt.Fprintln(w)
	win, _ := visibleWindow(fits, 0, 5)
	if len(win) == 0 {
		fmt.Fprintln(w, "  No matching GGUF LLMs found.")
	} else {
		for _, f := range win {
			formatModelRow(w, "  ", sum.SelectedGPU, f, false)
		}
	}
	fmt.Fprintln(w, "  \x1b[2mRun \"colabgpu\" for the 3-step interactive setup, or \"colabgpu <hf-repo> --serve\".\x1b[0m")
}

// RenderDeployed draws Step 3 of 3: hairline credential card + 5-action menu.
func RenderDeployed(w io.Writer, info colab.ProxyInfo, cursor int, openCodeNote, envCmd string) {
	var b bytes.Buffer
	b.WriteByte('\n')
	writeCardBox(&b, fmt.Sprintf("%s · %s", truncName(info.Model, 44), catalog.ChipDisplayName(info.GPU)), deployedCardLines(info))
	b.WriteByte('\n')
	opt0 := "Connect & launch pi agent (vanilla)"
	if msg, ok := strings.CutPrefix(openCodeNote, "install:pi|"); ok {
		fmt.Fprintf(&b, "  \x1b[32mConnected:\x1b[0m %s\n  \x1b[32mTrust CA:\x1b[0m  %s\n  \x1b[33mPress Enter again to install pi now (pi.dev)\x1b[0m\n\n", msg, envCmd)
		opt0 = "Install & launch pi agent now"
	} else if openCodeNote != "" {
		modelID, _, _ := strings.Cut(strings.TrimSpace(info.Model), ":")
		fmt.Fprintf(&b, "  \x1b[32mConnected:\x1b[0m %s\n  \x1b[32mTrust CA:\x1b[0m  %s\n  \x1b[33mRun: pi --no-extensions --no-skills --no-prompt-templates --thinking off --provider colabgpu --model %s\x1b[0m\n\n", openCodeNote, envCmd, modelID)
	}
	opts := []string{opt0, "Chat right here", "Switch model on this GPU", "Close app & keep GPU warm", "Stop & delete GPU"}
	for i, lbl := range opts {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[1;36m> \x1b[0m"
			lbl = "\x1b[1m" + lbl + "\x1b[0m"
		} else if i >= 2 {
			lbl = "\x1b[2m" + lbl + "\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc keep warm · Ctrl+C delete GPU\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func deployedCardLines(info colab.ProxyInfo) []string {
	pqc := info.PQCGroup
	if pqc == "" {
		pqc = "TLS 1.3"
	}
	lines := []string{
		"\x1b[2mBase URL:\x1b[0m  \x1b[36m" + info.BaseURL + "\x1b[0m",
		"\x1b[2mAPI Key:\x1b[0m   " + info.APIKey,
		"\x1b[2mCA Cert:\x1b[0m   \x1b[2m" + info.CACertPath + "\x1b[0m",
		fmt.Sprintf("\x1b[2mTLS:\x1b[0m       \x1b[36mTLS 1.3 · %s · ECDSA P-384 · 30m idle / 2h max\x1b[0m", pqc),
	}
	if info.ContextSize > 0 {
		lines = append(lines, fmt.Sprintf("\x1b[2mContext:\x1b[0m   \x1b[32m%d tokens (auto-adjusted)\x1b[0m", info.ContextSize))
	}
	if info.LastTPS > 0 {
		sp := formatSparkline(info.TPSHistory)
		if sp != "" {
			sp += " "
		}
		lines = append(lines, "\x1b[2mSpeed:\x1b[0m     "+sp+formatTPSBar(info.LastTPS))
	}
	if cost := formatCUFuel(info.Balance, info.BurnRate); cost != "" {
		lines = append(lines, "\x1b[2mCost:\x1b[0m      "+cost)
	}
	return lines
}

func writeHeader(w io.Writer, sum ComputeSummary) {
	tier := sum.TierLabel
	if tier == "" {
		tier = sum.RawTier
	}
	cu := "\x1b[2mCU unknown\x1b[0m"
	if sum.CCU != nil {
		cu = fmt.Sprintf("\x1b[1;32m%.1f CU\x1b[0m", sum.CCU.CurrentBalance)
		if sum.CCU.ConsumptionRateHourly > 0 {
			cu += fmt.Sprintf(" \x1b[2m· %.1f/hr\x1b[0m", sum.CCU.ConsumptionRateHourly)
		}
	} else if sum.CCUError != "" {
		cu = "\x1b[33mCU err\x1b[0m"
	}
	fmt.Fprintf(w, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m· %s ·\x1b[0m %s\n", tier, cu)
}

func formatModelRow(w io.Writer, ptr, gpu string, f catalog.ModelFit, selected bool) {
	badge, fitText := formatFitCell(f, gpu)
	if f.Model.Gated {
		fitText += " \x1b[33m[gated]\x1b[0m"
	}
	name := fmt.Sprintf("%-34s", truncName(f.Model.ID, 34))
	if selected {
		name = "\x1b[1m" + name + "\x1b[0m"
	}
	fmt.Fprintf(w, "  %s%s %s \x1b[36m%6s\x1b[0m  %s\n", ptr, badge, name, formatBytesGB(f.Model.Q4Bytes), fitText)
}
