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

func visibleStrings(items []string, cursor, max int) ([]string, int) {
	if len(items) <= max {
		return items, cursor
	}
	start := cursor - max/2
	if start < 0 {
		start = 0
	}
	if start+max > len(items) {
		start = len(items) - max
	}
	return items[start : start+max], cursor - start
}

// GPUChoices prepends "auto" before live eligible GPUs so Step 1 starts with smart failover.
func GPUChoices(eligible []string) []string {
	out := make([]string, 0, len(eligible)+1)
	out = append(out, "auto")
	return append(out, eligible...)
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

func filterFits(fits []catalog.ModelFit, query string) []catalog.ModelFit {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return fits
	}
	var out []catalog.ModelFit
	for _, f := range fits {
		if strings.Contains(strings.ToLower(f.Model.ID), q) {
			out = append(out, f)
		}
	}
	return out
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
