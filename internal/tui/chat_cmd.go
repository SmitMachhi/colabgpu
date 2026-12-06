// chat_cmd.go handles /help, /clear, /system, /stats, and /bench inside ChatLoop.
package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/infer"
)

const benchPrompt = "Write a 120-word technical explanation of how GPU KV caching speeds up autoregressive LLM decoding."

type chatSession struct {
	system   string
	history  []infer.Message
	tpsHist  []float64
	ttftHist []time.Duration
	totalTok int
}

func handleChatCommand(ctx context.Context, client *http.Client, baseURL, apiKey, model, q string, sess *chatSession, out io.Writer, onTPS func(float64)) (handled, exit bool) {
	low := strings.ToLower(q)
	switch {
	case low == "/quit" || low == "/exit" || low == "quit" || low == "exit":
		return true, true
	case low == "/help":
		fmt.Fprint(out, "\n  \x1b[2m/bench          Run speed benchmark (adds to leaderboard, not history)\n  /stats          Show session turns, avg/peak tok/s, avg TTFT\n  /system [text]  View or set system prompt\n  /clear          Reset conversation history\n  /quit           Return to menu\x1b[0m\n\n")
		return true, false
	case low == "/clear":
		sess.history = nil
		fmt.Fprint(out, "\n  \x1b[2mHistory cleared.\x1b[0m\n\n")
		return true, false
	case low == "/system" || strings.HasPrefix(low, "/system "):
		handleSystemCmd(q, sess, out)
		return true, false
	case low == "/stats":
		printChatStats(sess, out)
		return true, false
	case low == "/bench":
		runChatBenchmark(ctx, client, baseURL, apiKey, model, sess, out, onTPS)
		return true, false
	case strings.HasPrefix(q, "/"):
		fmt.Fprintf(out, "\n  \x1b[2mUnknown command %q (type /help)\x1b[0m\n\n", q)
		return true, false
	default:
		return false, false
	}
}

func handleSystemCmd(raw string, sess *chatSession, out io.Writer) {
	arg := strings.TrimSpace(strings.TrimSpace(raw)[7:])
	if arg == "" {
		if sess.system == "" {
			fmt.Fprint(out, "\n  \x1b[2mSystem prompt: (none) — set with /system <text>\x1b[0m\n\n")
			return
		}
		fmt.Fprintf(out, "\n  \x1b[2mSystem prompt: %s\x1b[0m\n\n", sess.system)
		return
	}
	sess.system = arg
	fmt.Fprintf(out, "\n  \x1b[2mSystem prompt set (%d chars).\x1b[0m\n\n", len(arg))
}

func printChatStats(sess *chatSession, out io.Writer) {
	turns := len(sess.history) / 2
	if len(sess.tpsHist) == 0 {
		fmt.Fprintf(out, "\n  \x1b[2mTurns: %d · Tokens: %d · no speed samples yet\x1b[0m\n\n", turns, sess.totalTok)
		return
	}
	sum, peak := 0.0, 0.0
	for _, v := range sess.tpsHist {
		sum += v
		if v > peak {
			peak = v
		}
	}
	avgTPS := sum / float64(len(sess.tpsHist))
	var sumTTFT time.Duration
	for _, d := range sess.ttftHist {
		sumTTFT += d
	}
	avgTTFT := sumTTFT / time.Duration(len(sess.ttftHist))
	sp := formatSparkline(sess.tpsHist)
	fmt.Fprintf(out, "\n  %s %s\n  \x1b[2mTurns: %d · Tokens: %d · Avg: %.1f tok/s · Peak: %.1f tok/s · Avg TTFT: %.2fs\x1b[0m\n\n",
		sp, formatTPSBar(avgTPS), turns, sess.totalTok, avgTPS, peak, avgTTFT.Seconds())
}

func runChatBenchmark(ctx context.Context, client *http.Client, baseURL, apiKey, model string, sess *chatSession, out io.Writer, onTPS func(float64)) {
	fmt.Fprintln(out, "\n  \x1b[2mRunning benchmark prompt...\x1b[0m")
	st, err := infer.ChatStreamStats(ctx, client, baseURL, apiKey, model, benchPrompt, io.Discard, false)
	if err != nil {
		fmt.Fprintf(out, "  \x1b[33mBenchmark error: %v\x1b[0m\n\n", err)
		return
	}
	sess.record(st)
	if onTPS != nil && st.TPS > 0 {
		onTPS(st.TPS)
	}
	lines := []string{
		"Speed:    " + formatTPSBar(st.TPS),
		fmt.Sprintf("Tokens:   %d", st.Tokens),
		fmt.Sprintf("TTFT:     %.2fs", st.TTFT.Seconds()),
		fmt.Sprintf("Duration: %.2fs", st.Total.Seconds()),
	}
	var card bytes.Buffer
	card.WriteByte('\n')
	writeCardBox(&card, "Benchmark · "+truncName(model, 40), lines)
	card.WriteByte('\n')
	_, _ = io.WriteString(out, card.String())
}

func (s *chatSession) record(st infer.StreamStats) {
	s.totalTok += st.Tokens
	if st.TPS > 0 {
		s.tpsHist = append(s.tpsHist, st.TPS)
		s.ttftHist = append(s.ttftHist, st.TTFT)
	}
}
