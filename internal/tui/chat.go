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
	const width = 12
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
	return fmt.Sprintf("%s  %.1f tok/s", thinRail(fill, width, color), tps)
}

// FormatTPSMeter renders the per-turn speed meter (bar, tok/s, token count, TTFT, total duration).
func FormatTPSMeter(st infer.StreamStats) string {
	return fmt.Sprintf("  %s · %d tok · TTFT %.2fs · %.1fs",
		formatTPSBar(st.TPS), st.Tokens, st.TTFT.Seconds(), st.Total.Seconds())
}

// ChatLoop reads interactive multi-turn turns and slash commands over the PQC endpoint.
func ChatLoop(ctx context.Context, client *http.Client, baseURL, apiKey, model string, in io.Reader, out io.Writer, onTPS func(float64)) error {
	fmt.Fprintf(out, "\n  READY on %s (model: %s)\n  \x1b[2mMulti-turn chat · /bench · /stats · /system · /clear · /help · /quit\x1b[0m\n\n", baseURL, model)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var sess chatSession
	for {
		promptPrefix := "  > "
		if turns := len(sess.history) / 2; turns > 0 {
			promptPrefix = fmt.Sprintf("  \x1b[2m[%d]\x1b[0m > ", turns)
		}
		fmt.Fprint(out, promptPrefix)
		if !sc.Scan() {
			return nil
		}
		q := strings.TrimSpace(sc.Text())
		if q == "" {
			continue
		}
		if handled, exit := handleChatCommand(ctx, client, baseURL, apiKey, model, q, &sess, out, onTPS); handled {
			if exit {
				return nil
			}
			continue
		}
		msgs := buildChatMessages(&sess, q)
		fmt.Fprintln(out)
		st, err := infer.ChatMessagesStats(ctx, client, baseURL, apiKey, model, msgs, out, true)
		if err != nil {
			fmt.Fprintf(out, "\n  error: %v\n\n", err)
			continue
		}
		sess.history = append(sess.history, infer.Message{Role: "user", Content: q}, infer.Message{Role: "assistant", Content: st.Reply})
		sess.record(st)
		printTurnSummary(&sess, st, out, onTPS)
	}
}

func buildChatMessages(sess *chatSession, prompt string) []infer.Message {
	msgs := make([]infer.Message, 0, len(sess.history)+2)
	if sess.system != "" {
		msgs = append(msgs, infer.Message{Role: "system", Content: sess.system})
	}
	msgs = append(msgs, sess.history...)
	return append(msgs, infer.Message{Role: "user", Content: prompt})
}

func printTurnSummary(sess *chatSession, st infer.StreamStats, out io.Writer, onTPS func(float64)) {
	if st.TPS > 0 || st.Tokens > 0 {
		line := FormatTPSMeter(st)
		if sp := formatSparkline(sess.tpsHist); sp != "" {
			line = "  " + sp + " " + strings.TrimPrefix(line, " ")
		}
		fmt.Fprintf(out, "\n%s  \x1b[2m(turn %d)\x1b[0m\n", line, len(sess.history)/2)
		if onTPS != nil && st.TPS > 0 {
			onTPS(st.TPS)
		}
	}
	fmt.Fprintln(out)
}
