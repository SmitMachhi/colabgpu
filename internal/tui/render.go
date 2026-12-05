// render.go draws Screen 1 (live compute + color-coded LLMs) and Screen 2 (deployed PQC API).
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
	ActiveRuntimes int
	Specs          []colab.UnlockedSpec
	EligibleGPUs   []string
	SelectedGPU    string
	Warm           *colab.ProxyInfo
}

// RenderScreen draws the live compute header, GPU selector pills, query line, and color-coded models.
func RenderScreen(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, query string, cursor int, interactive bool) {
	var buf bytes.Buffer
	target := w
	if interactive {
		target = &buf
	}
	writeHeader(target, sum)
	writeComputeBar(target, sum)
	if interactive {
		fmt.Fprintf(target, "\n  > Paste HF URL / org/repo, or search: %s_\n", query)
	}
	writeModels(target, sum.SelectedGPU, fits, query, cursor, interactive)
	if interactive {
		fmt.Fprintln(target, "  Up/Down: select · Tab: GPU · Type/Paste: HF GGUF · Enter: deploy · Esc: quit")
		flushInteractiveFrame(w, buf.String())
		return
	}
	fmt.Fprintln(target, `  Run "colabllm" for interactive picker, or "colabllm <hf-repo> --serve".`)
}

// RenderDeployed draws Screen 2 showing the live post-quantum HTTPS endpoint and OpenCode setup.
func RenderDeployed(w io.Writer, info colab.ProxyInfo, openCodeNote, envCmd string) {
	var buf bytes.Buffer
	shape := ""
	if info.Shape == "SHAPE_HIGHMEM" {
		shape = " (High-RAM)"
	}
	fmt.Fprintf(&buf, "\n  READY · %s on %s%s\n\n", info.Model, info.GPU, shape)
	pqc := info.PQCGroup
	if pqc == "" {
		pqc = "X25519MLKEM768 (PQC)"
	}
	fmt.Fprintf(&buf, "  SECURE LOCAL API (127.0.0.1 · TLS 1.3 · %s · ECDSA P-384 · 256-bit key)\n", pqc)
	fmt.Fprintf(&buf, "    Base URL:  %s\n", info.BaseURL)
	fmt.Fprintf(&buf, "    API Key:   %s\n", info.APIKey)
	fmt.Fprintf(&buf, "    CA Cert:   %s\n", info.CACertPath)
	fmt.Fprintf(&buf, "    Model:     %s\n\n", info.Model)
	if openCodeNote != "" {
		fmt.Fprintf(&buf, "  OPENCODE CONFIGURED: %s\n", openCodeNote)
		fmt.Fprintf(&buf, "    Trust CA:  %s\n", envCmd)
		fmt.Fprintln(&buf, "    Launch:    opencode  ->  /models  ->  select colabllm")
	} else {
		fmt.Fprintln(&buf, "  OPENCODE: press 'o' to auto-configure ~/.config/opencode/opencode.json")
	}
	fmt.Fprintln(&buf, "\n  [Enter: chat here · o: setup OpenCode · s: stop & free GPU]")
	flushInteractiveFrame(w, buf.String())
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
	cu := "live"
	if sum.CCU != nil {
		cu = fmt.Sprintf("%.1f CU", sum.CCU.CurrentBalance)
	}
	fmt.Fprintf(w, "\n  colabllm · %s · %s · Active: %d\n", tier, cu, sum.ActiveRuntimes)
	if sum.Warm != nil {
		fmt.Fprintf(w, "  Warm: %s on %s -> %s\n", sum.Warm.Model, sum.Warm.GPU, sum.Warm.BaseURL)
	}
}

func writeComputeBar(w io.Writer, sum ComputeSummary) {
	if len(sum.EligibleGPUs) == 0 {
		return
	}
	var pills []string
	for _, g := range sum.EligibleGPUs {
		label := g
		if hasHighMem(sum.Specs, g) {
			label += " High-RAM"
		}
		if strings.EqualFold(g, sum.SelectedGPU) {
			pills = append(pills, fmt.Sprintf("\x1b[36m[%s]\x1b[0m", label))
		} else {
			pills = append(pills, label)
		}
	}
	fmt.Fprintf(w, "  Compute: %s\n", strings.Join(pills, "  "))
}

func writeModels(w io.Writer, selectedGPU string, fits []catalog.ModelFit, query string, cursor int, interactive bool) {
	fmt.Fprintln(w, "\n  "+strings.Repeat("-", 78))
	fmt.Fprintf(w, "     %-34s %7s  %6s  %s\n", "MODEL", "PARAMS", "DLS", "FIT ("+selectedGPU+")")
	if len(fits) == 0 && query != "" {
		fmt.Fprintf(w, "    No list match — press Enter to fetch %q live from Hugging Face\n", query)
	}
	for i, f := range fits {
		ptr := "  "
		if interactive && i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		badge, fitText := formatFitCell(f, selectedGPU)
		sizeStr := FormatCount(f.Model.Params)
		if f.Model.Q4Bytes > 0 {
			sizeStr = fmt.Sprintf("%.0fGB", float64(f.Model.Q4Bytes)/1e9)
		}
		fmt.Fprintf(w, "  %s%s %-34s %7s  %6s  %s\n",
			ptr, badge, truncName(f.Model.ID, 34), sizeStr, FormatCount(int64(f.Model.Downloads)), fitText)
	}
	fmt.Fprintln(w, "  "+strings.Repeat("-", 78))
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

// FormatCount formats large integers concisely (e.g., 27.3B, 8.7M, 49K).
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
