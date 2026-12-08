// Package infer streams single prompts and concurrent JSONL batches over OpenAI /v1/chat/completions.
package infer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type StreamStats struct {
	Tokens int
	TTFT   time.Duration
	Total  time.Duration
	TPS    float64
	Reply  string
}

// ChatStreamStats streams a single user prompt and returns TTFT/TPS stats.
func ChatStreamStats(ctx context.Context, client *http.Client, baseURL, apiKey, model, prompt string, out io.Writer, styled bool) (StreamStats, error) {
	return ChatMessagesStats(ctx, client, baseURL, apiKey, model, []Message{{Role: "user", Content: prompt}}, out, styled)
}

// ChatMessagesStats streams full multi-turn messages with optional dim reasoning separation.
func ChatMessagesStats(ctx context.Context, client *http.Client, baseURL, apiKey, model string, msgs []Message, out io.Writer, styled bool) (StreamStats, error) {
	payload := map[string]any{"model": model, "stream": true, "messages": msgs}
	return streamChatPayload(ctx, client, baseURL, apiKey, "", payload, out, styled)
}

// WarmupStreamStats runs a quiet bounded-token warmup stream that preserves proxy idle timers.
func WarmupStreamStats(ctx context.Context, client *http.Client, baseURL, apiKey, model string, maxTokens int) (StreamStats, error) {
	payload := map[string]any{
		"model": model, "stream": true,
		"messages": []Message{{Role: "user", Content: "Count from 1 to 64."}},
	}
	if maxTokens > 0 {
		payload["max_tokens"] = maxTokens
	}
	return streamChatPayload(ctx, client, baseURL, apiKey, "warmup", payload, io.Discard, false)
}

func streamChatPayload(ctx context.Context, client *http.Client, baseURL, apiKey, internalTag string, payload map[string]any, out io.Writer, styled bool) (StreamStats, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Minute}
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return StreamStats{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if internalTag != "" {
		req.Header.Set("X-Colabgpu-Internal", internalTag)
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return StreamStats{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return StreamStats{}, fmt.Errorf("inference HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return readSSE(resp.Body, out, start, styled)
}

func readSSE(r io.Reader, out io.Writer, start time.Time, styled bool) (StreamStats, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 2<<20)
	var st StreamStats
	var reply strings.Builder
	var firstTok time.Time
	inReason, serverTPS, serverTok := false, 0.0, 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		n, nextR, sTok, sTPS := handleSSEData(data, out, &reply, styled, inReason)
		inReason = nextR
		if n > 0 && firstTok.IsZero() {
			firstTok = time.Now()
		}
		st.Tokens += n
		if sTok > 0 {
			serverTok = sTok
		}
		if sTPS > 0 {
			serverTPS = sTPS
		}
	}
	if styled && inReason {
		_, _ = io.WriteString(out, "\x1b[0m")
	}
	st.Reply = reply.String()
	finalizeStats(&st, start, firstTok, serverTok, serverTPS)
	return st, sc.Err()
}

func finalizeStats(st *StreamStats, start, firstTok time.Time, serverTok int, serverTPS float64) {
	st.Total = time.Since(start)
	if !firstTok.IsZero() {
		st.TTFT = firstTok.Sub(start)
	}
	if serverTok > 0 {
		st.Tokens = serverTok
	}
	genDur := time.Since(firstTok)
	switch {
	case serverTPS > 0:
		st.TPS = serverTPS
	case st.Tokens > 0 && !firstTok.IsZero() && genDur > 0:
		st.TPS = float64(st.Tokens) / genDur.Seconds()
	case st.Tokens > 0 && st.Total > 0:
		st.TPS = float64(st.Tokens) / st.Total.Seconds()
	}
}

func handleSSEData(data string, out io.Writer, reply *strings.Builder, styled, inReason bool) (tokens int, nextInReason bool, srvTok int, srvTPS float64) {
	var chunk struct {
		Choices []struct {
			Delta struct {
				ReasoningContent string `json:"reasoning_content"`
				Content          string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
		Timings *struct {
			PredictedN         int     `json:"predicted_n"`
			PredictedPerSecond float64 `json:"predicted_per_second"`
		} `json:"timings"`
	}
	if json.Unmarshal([]byte(data), &chunk) != nil {
		return 0, inReason, 0, 0
	}
	if chunk.Timings != nil {
		srvTok, srvTPS = chunk.Timings.PredictedN, chunk.Timings.PredictedPerSecond
	}
	if len(chunk.Choices) == 0 {
		return 0, inReason, srvTok, srvTPS
	}
	d := chunk.Choices[0].Delta
	if d.ReasoningContent != "" {
		tokens++
		if styled && !inReason {
			_, _ = io.WriteString(out, "\x1b[2m")
			inReason = true
		}
		_, _ = io.WriteString(out, d.ReasoningContent)
	}
	if d.Content != "" {
		tokens++
		if reply != nil {
			reply.WriteString(d.Content)
		}
		if styled && inReason {
			_, _ = io.WriteString(out, "\x1b[0m\n\n")
			inReason = false
		}
		_, _ = io.WriteString(out, d.Content)
	}
	return tokens, inReason, srvTok, srvTPS
}
