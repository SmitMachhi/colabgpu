// render.go formats the Colab compute overview and GGUF model table.
package tui

import (
	"fmt"
	"io"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

type GPUView struct {
	GPU      catalog.GPU `json:"gpu"`
	Shapes   []string    `json:"shapes,omitempty"`
	HoursEst float64     `json:"hours_est,omitempty"`
}

type ComputeSummary struct {
	PlanName       string
	RawTier        string
	Badge          string
	AllowanceCU    int
	ActiveRuntimes int
	GPUs           []GPUView
	EligibleCodes  []string
	TPUs           []string
	ModelSource    string
	Warm           *colab.ProxyInfo
}

// RenderScreen draws the unlocked Colab compute breakdown and model table.
func RenderScreen(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, cursor int, interactive bool) {
	if interactive {
		fmt.Fprint(w, "\x1b[H\x1b[2J")
	}
	writeHeader(w, sum)
	writeComputeTable(w, sum)
	writeModelsTable(w, sum.ModelSource, fits, cursor, interactive)
	if interactive {
		fmt.Fprintln(w, "  [Up/Down: model · Left/Right: GPU · Enter: start · /: HF search · q: quit]")
	} else {
		fmt.Fprintln(w, `  Run "colabllm" for interactive arrow-key mode, or "colabllm run <model>".`)
	}
}

func writeHeader(w io.Writer, sum ComputeSummary) {
	tierSuffix := ""
	if sum.RawTier != "" {
		tierSuffix = fmt.Sprintf(" (%s)", sum.RawTier)
	}
	fmt.Fprintf(w, "\n  COLABLLM · %s%s   %s\n", sum.PlanName, tierSuffix, sum.Badge)
	if sum.AllowanceCU > 0 {
		fmt.Fprintf(w, "  Allowance: ~%d CU/mo · Active runtimes: %d\n", sum.AllowanceCU, sum.ActiveRuntimes)
	} else {
		fmt.Fprintf(w, "  Active runtimes: %d\n", sum.ActiveRuntimes)
	}
	if sum.Warm != nil {
		fmt.Fprintf(w, "  WARM: %s on %s -> %s\n", sum.Warm.Model, sum.Warm.GPU, sum.Warm.LocalURL)
	}
}

func writeComputeTable(w io.Writer, sum ComputeSummary) {
	if len(sum.GPUs) == 0 && len(sum.TPUs) == 0 {
		return
	}
	fmt.Fprintln(w, "\n  YOUR UNLOCKED COMPUTE")
	for _, gv := range sum.GPUs {
		hrs := "pay-as-you-go"
		if gv.HoursEst > 0 {
			hrs = fmt.Sprintf("~%.0fh/mo", gv.HoursEst)
		}
		fmt.Fprintf(w, "  %-4s  %-22s %3d GB  %-14s %5.2f CU/h  %s\n",
			gv.GPU.Code, truncName(gv.GPU.Name, 22), gv.GPU.VRAMGB, formatShapes(gv.Shapes), gv.GPU.CUPerHour, hrs)
	}
	if len(sum.TPUs) > 0 {
		fmt.Fprintf(w, "  TPU   %s (Standard)\n", strings.Join(sum.TPUs, ", "))
	}
}

func writeModelsTable(w io.Writer, source string, fits []catalog.ModelFit, cursor int, interactive bool) {
	label := source
	if label == "" {
		label = "models"
	}
	fmt.Fprintf(w, "\n  MODELS (%s)\n", label)
	fmt.Fprintln(w, "  "+strings.Repeat("-", 78))
	fmt.Fprintf(w, "    %-34s %6s  %6s  %-5s  %-10s  %s\n", "MODEL", "DLS", "SIZE", "GPU", "SPEED", "COST")
	for i, f := range fits {
		marker := "  "
		if interactive && i == cursor {
			marker = "\x1b[36m> \x1b[0m"
		}
		spd := fmt.Sprintf("~%3d tok/s", f.EstTPS)
		if f.Measured {
			spd = fmt.Sprintf("%4d tok/s", f.EstTPS)
		}
		fmt.Fprintf(w, "  %s%-34s %6s  %5.1fG  %-5s  %-10s  %.2f CU/h\n",
			marker, truncName(f.Model.Name, 34), FormatDownloads(f.Model.Downloads),
			f.Model.SizeGB, f.BestGPU.Code, spd, f.BestGPU.CUPerHour)
	}
	fmt.Fprintln(w, "  "+strings.Repeat("-", 78))
}

// FormatDownloads formats Hugging Face download counts concisely (e.g., 4.9M, 820K).
func FormatDownloads(n int) string {
	switch {
	case n <= 0:
		return "-"
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.0fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatShapes(shapes []string) string {
	if len(shapes) == 0 {
		return "Std"
	}
	out := make([]string, 0, len(shapes))
	for _, s := range shapes {
		if strings.EqualFold(s, "Standard") {
			out = append(out, "Std")
		} else {
			out = append(out, s)
		}
	}
	return strings.Join(out, " + ")
}

func truncName(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}
