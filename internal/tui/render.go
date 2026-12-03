// render.go formats live Colab subscription specs, CCU balance, and live Hugging Face models.
package tui

import (
	"fmt"
	"io"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

type ComputeSummary struct {
	RawTier        string
	CCU            *colab.CCUInfo
	ActiveRuntimes int
	Specs          []colab.UnlockedSpec
	EligibleGPUs   []string
	Warm           *colab.ProxyInfo
}

// RenderScreen draws the live Colab account state and live Hugging Face model table.
func RenderScreen(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, cursor int, interactive bool) {
	if interactive {
		fmt.Fprint(w, "\x1b[H\x1b[2J")
	}
	writeHeader(w, sum)
	writeComputeTable(w, sum)
	writeModelsTable(w, fits, cursor, interactive)
	if interactive {
		fmt.Fprintln(w, "  [Up/Down: model · Left/Right: GPU · Enter: start · /: HF search · q: quit]")
	} else {
		fmt.Fprintln(w, `  Run "colabllm" for interactive arrow-key mode, or "colabllm run -m <hf-repo>".`)
	}
}

func writeHeader(w io.Writer, sum ComputeSummary) {
	fmt.Fprintf(w, "\n  COLABLLM · %s   [LIVE]\n", sum.RawTier)
	if sum.CCU != nil {
		fmt.Fprintf(w, "  Balance: %.2f CU · Burn rate: %.2f CU/h · Active runtimes: %d\n",
			sum.CCU.CurrentBalance, sum.CCU.ConsumptionRateHourly, sum.ActiveRuntimes)
	} else {
		fmt.Fprintf(w, "  Active runtimes: %d\n", sum.ActiveRuntimes)
	}
	if sum.Warm != nil {
		fmt.Fprintf(w, "  WARM: %s on %s -> %s\n", sum.Warm.Model, sum.Warm.GPU, sum.Warm.LocalURL)
	}
}

func writeComputeTable(w io.Writer, sum ComputeSummary) {
	if len(sum.Specs) == 0 {
		return
	}
	fmt.Fprintln(w, "\n  YOUR UNLOCKED COMPUTE")
	for _, s := range sum.Specs {
		fmt.Fprintf(w, "  %-12s %-6s %s\n", s.Variant, s.Accelerator, strings.Join(s.Shapes, ", "))
	}
}

func writeModelsTable(w io.Writer, fits []catalog.ModelFit, cursor int, interactive bool) {
	fmt.Fprintln(w, "\n  MODELS (live huggingface.co/api/models)")
	fmt.Fprintln(w, "  "+strings.Repeat("-", 78))
	fmt.Fprintf(w, "    %-34s %7s  %6s  %5s  %-5s  %s\n", "MODEL", "PARAMS", "DLS", "LIKES", "GPU", "MEASURED")
	for i, f := range fits {
		marker := "  "
		if interactive && i == cursor {
			marker = "\x1b[36m> \x1b[0m"
		}
		meas := "-"
		if f.MeasuredTPS > 0 {
			meas = fmt.Sprintf("%.1f tok/s", f.MeasuredTPS)
		}
		fmt.Fprintf(w, "  %s%-34s %7s  %6s  %5s  %-5s  %s\n",
			marker, truncName(f.Model.ID, 34), FormatCount(f.Model.Params),
			FormatCount(int64(f.Model.Downloads)), FormatCount(int64(f.Model.Likes)),
			f.BestGPU, meas)
	}
	fmt.Fprintln(w, "  "+strings.Repeat("-", 78))
}

// FormatCount formats large integers concisely (e.g., 30.5B, 4.9M, 820K).
func FormatCount(n int64) string {
	switch {
	case n <= 0:
		return "-"
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1_000_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.0fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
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
