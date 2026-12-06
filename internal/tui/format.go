// format.go holds pure display, filtering, and windowing helpers for TUI steps.
package tui

import (
	"fmt"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

func visibleWindow(fits []catalog.ModelFit, cursor, max int) ([]catalog.ModelFit, int) {
	if len(fits) <= max {
		return fits, cursor
	}
	start := cursor - max/2
	if start < 0 {
		start = 0
	}
	if start+max > len(fits) {
		start = len(fits) - max
	}
	return fits[start : start+max], cursor - start
}

type Step1Choice struct {
	Kind        string
	GPU         string
	RuntimeName string
	Model       string
	BaseURL     string
}

// BuildStep1Choices puts live resumable/reusable compute first, then Auto, then unlocked GPUs.
func BuildStep1Choices(sum ComputeSummary) []Step1Choice {
	out := make([]Step1Choice, 0, len(sum.Running)+len(sum.EligibleGPUs)+1)
	for _, r := range sum.Running {
		if len(r.Models) > 0 {
			out = append(out, Step1Choice{Kind: "resume", GPU: r.GPU, RuntimeName: r.RuntimeName, Model: r.Models[0], BaseURL: r.BaseURL})
		} else {
			out = append(out, Step1Choice{Kind: "reuse", GPU: r.GPU, RuntimeName: r.RuntimeName})
		}
	}
	out = append(out, Step1Choice{Kind: "auto", GPU: "auto"})
	for _, g := range sum.EligibleGPUs {
		out = append(out, Step1Choice{Kind: "gpu", GPU: g})
	}
	return out
}

func formatFitCell(f catalog.ModelFit, gpu string) (badge, text string) {
	grade, label := catalog.FitGrade(f.Model, gpu)
	if f.MeasuredTPS > 0 {
		label = fmt.Sprintf("%.1f tok/s", f.MeasuredTPS)
	}
	switch grade {
	case "good":
		return "\x1b[32m●\x1b[0m", "\x1b[32m" + label + "\x1b[0m"
	case "ok":
		return "\x1b[33m◐\x1b[0m", "\x1b[33m" + label + "\x1b[0m"
	case "bad":
		return "\x1b[31m○\x1b[0m", "\x1b[31m" + label + "\x1b[0m"
	default:
		return "·", label
	}
}

// FormatBytesGB formats byte sizes cleanly in GB (e.g., 17GB, 5.2GB) or "-" when unknown.
func FormatBytesGB(n int64) string {
	if n <= 0 {
		return "-"
	}
	gb := float64(n) / 1e9
	if gb >= 10 {
		return fmt.Sprintf("%.0fGB", gb)
	}
	return fmt.Sprintf("%.1fGB", gb)
}

// FormatCostLine renders live CU burn rate, hours remaining, and balance without prebaked estimates.
func FormatCostLine(balance, burnRate float64) string {
	if balance <= 0 && burnRate <= 0 {
		return ""
	}
	if burnRate > 0 {
		if balance <= 0 {
			return fmt.Sprintf("%.1f CU/hr", burnRate)
		}
		hrs := balance / burnRate
		if hrs >= 10 {
			return fmt.Sprintf("%.1f CU/hr · ~%.0fh left (%.1f CU)", burnRate, hrs, balance)
		}
		return fmt.Sprintf("%.1f CU/hr · ~%.1fh left (%.1f CU)", burnRate, hrs, balance)
	}
	return fmt.Sprintf("%.1f CU available", balance)
}

// FormatCategoryTabs formats Step 2 category tabs plus a calm position counter.
func FormatCategoryTabs(categories []string, active, cursor, total int) string {
	var parts []string
	for i, c := range categories {
		if i == active {
			parts = append(parts, "\x1b[36m["+c+"]\x1b[0m")
		} else {
			parts = append(parts, "\x1b[2m"+c+"\x1b[0m")
		}
	}
	line := strings.Join(parts, "  ")
	if pos := cursor + 1; cursor >= 0 && total > 0 {
		if pos > total {
			pos = total
		}
		line += fmt.Sprintf("  \x1b[2m(%d/%d)\x1b[0m", pos, total)
	} else if total > 0 {
		line += fmt.Sprintf("  \x1b[2m(%d models)\x1b[0m", total)
	}
	return line
}

func gpuHeader(sum ComputeSummary) (hdr, gradeGPU string) {
	hdr, gradeGPU = sum.SelectedGPU, sum.SelectedGPU
	if strings.EqualFold(hdr, "auto") {
		hdr = "Auto (best available GPU)"
		if len(sum.EligibleGPUs) > 0 {
			gradeGPU = sum.EligibleGPUs[0]
		}
	} else if hasHighMem(sum.Specs, hdr) {
		hdr += " High-RAM"
	}
	return hdr, gradeGPU
}

func step2Window(totalRows, cursor, max int) (start, end int) {
	if totalRows <= max {
		return 0, totalRows
	}
	start = cursor - max/2
	if start < 0 {
		start = 0
	}
	if start+max > totalRows {
		start = totalRows - max
	}
	return start, start + max
}

func hasHighMem(specs []colab.UnlockedSpec, gpu string) bool {
	for _, s := range specs {
		if s.Variant == "VARIANT_GPU" && strings.EqualFold(s.Accelerator, gpu) {
			for _, sh := range s.Shapes {
				if sh == "SHAPE_HIGHMEM" {
					return true
				}
			}
		}
	}
	return false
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

func appendPrintable(cur string, chunk []byte) string {
	var b strings.Builder
	b.WriteString(cur)
	for _, c := range chunk {
		if c >= 0x20 && c < 0x7f {
			b.WriteByte(c)
		}
	}
	return b.String()
}
