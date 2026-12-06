// chat.go runs the interactive chat loop with a live color-coded TPS meter.
package tui

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/infer"
)

// FormatTPSBar formats a 14-cell color-coded speed bar + tok/s readout.
func formatTPSBar(tps float64) string {
	const width = 14
	fill := int(math.Round((tps / 60.0) * width))
	if fill < 1 && tps > 0 {
		fill = 1
	}
	if fill > width {
		fill = width
	}
	color := "\x1b[33m"
	if tps >= 25 {
		color = "\x1b[32m"
	} else if tps >= 10 {
		color = "\x1b[36m"
	}
	bar := color + strings.Repeat("█", fill) + "\x1b[0m" + strings.Repeat("░", width-fill)
	return fmt.Sprintf("[%s] %.1f tok/s", bar, tps)
}

// FormatTPSMeter renders the per-turn speed meter (bar, tok/s, token count, TTFT, total duration).
func FormatTPSMeter(st infer.StreamStats) string {
	return fmt.Sprintf("  %s · %d tok · TTFT %.2fs · %.1fs",
		formatTPSBar(st.TPS), st.Tokens, st.TTFT.Seconds(), st.Total.Seconds())
}

// ChatLoop reads interactive turns over the authenticated PQC HTTPS endpoint until /quit or EOF.
func ChatLoop(ctx context.Context, client *http.Client, baseURL, apiKey, model string, in io.Reader, out io.Writer, onTPS func(float64)) error {
	fmt.Fprintf(out, "\n  READY on %s (model: %s)\n  Type a prompt or /quit:\n\n", baseURL, model)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var tpsHist []float64
	for {
		fmt.Fprint(out, "  > ")
		if !sc.Scan() {
			return nil
		}
		q := strings.TrimSpace(sc.Text())
		if q == "" {
			continue
		}
		if q == "/quit" || q == "quit" || q == "exit" {
			return nil
		}
		fmt.Fprintln(out)
		st, err := infer.ChatStreamStats(ctx, client, baseURL, apiKey, model, q, out, true)
		if err != nil {
			fmt.Fprintf(out, "\n  error: %v\n", err)
		} else if st.TPS > 0 || st.Tokens > 0 {
			if st.TPS > 0 {
				tpsHist = append(tpsHist, st.TPS)
			}
			line := FormatTPSMeter(st)
			if sp := formatSparkline(tpsHist); sp != "" {
				line = "  " + sp + " " + strings.TrimPrefix(line, " ")
			}
			fmt.Fprintf(out, "\n%s\n", line)
			if onTPS != nil && st.TPS > 0 {
				onTPS(st.TPS)
			}
		}
		fmt.Fprintln(out)
	}
}
