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
	if f.Model.IsNinfer {
		if gpu == "G4" {
			fitText += " \x1b[33m⚡ Turbo\x1b[0m"
		} else {
			fitText += " \x1b[2m⚡ Turbo · G4\x1b[0m"
		}
	}
	if f.Model.Gated {
		fitText += " \x1b[33m[gated]\x1b[0m"
	}
	name := fmt.Sprintf("%-34s", truncName(f.Model.ID, 34))
	if selected {
		name = "\x1b[1m" + name + "\x1b[0m"
	}
	fmt.Fprintf(w, "  %s%s %s \x1b[36m%6s\x1b[0m  %s\n", ptr, badge, name, formatBytesGB(f.Model.Q4Bytes), fitText)
}
