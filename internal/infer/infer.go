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
	"sync"
	"time"
)

type BatchIn struct {
	ID     string `json:"id"`
	Prompt string `json:"prompt"`
}

type BatchOut struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Tokens int    `json:"tokens"`
	MS     int64  `json:"ms"`
	Error  string `json:"error,omitempty"`
}

// ChatStream sends one prompt with stream=true and writes text chunks to out.
func ChatStream(ctx context.Context, client *http.Client, baseURL, model, prompt string, out io.Writer) (int, time.Duration, error) {
	return ChatStreamAuth(ctx, client, baseURL, "", model, prompt, out)
}

// ChatStreamAuth sends one prompt with optional Bearer apiKey and streams SSE chunks to out.
func ChatStreamAuth(ctx context.Context, client *http.Client, baseURL, apiKey, model, prompt string, out io.Writer) (int, time.Duration, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Minute}
	}
	payload := map[string]any{
		"model":    model,
		"stream":   true,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, 0, fmt.Errorf("inference HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	tokens, err := readSSE(resp.Body, out)
	return tokens, time.Since(start), err
}

func readSSE(r io.Reader, out io.Writer) (int, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 2<<20)
	tokens := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					ReasoningContent string `json:"reasoning_content"`
					Content          string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) == nil && len(chunk.Choices) > 0 {
			d := chunk.Choices[0].Delta
			if d.ReasoningContent != "" {
				tokens++
				_, _ = io.WriteString(out, d.ReasoningContent)
			}
			if d.Content != "" {
				tokens++
				_, _ = io.WriteString(out, d.Content)
			}
		}
	}
	return tokens, sc.Err()
}

// BatchJSONL reads BatchIn JSONL lines from in and writes BatchOut lines using concurrent workers.
func BatchJSONL(ctx context.Context, client *http.Client, baseURL, model string, jobs int, in io.Reader, out io.Writer) (float64, error) {
	return BatchJSONLAuth(ctx, client, baseURL, "", model, jobs, in, out)
}

// BatchJSONLAuth runs concurrent JSONL batch inference with optional Bearer apiKey.
func BatchJSONLAuth(ctx context.Context, client *http.Client, baseURL, apiKey, model string, jobs int, in io.Reader, out io.Writer) (float64, error) {
	if jobs <= 0 {
		jobs = 4
	}
	items, err := readBatchInputs(in)
	if err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 0, nil
	}
	ch := make(chan BatchIn, len(items))
	for _, it := range items {
		ch <- it
	}
	close(ch)

	var mu sync.Mutex
	var totalTokens int
	var totalDur time.Duration
	var wg sync.WaitGroup
	for i := 0; i < jobs; i++ {
		wg.Add(1)
		go runBatchWorker(ctx, client, baseURL, apiKey, model, ch, out, &mu, &totalTokens, &totalDur, &wg)
	}
	wg.Wait()
	if totalDur <= 0 || totalTokens == 0 {
		return 0, nil
	}
	return float64(totalTokens) / totalDur.Seconds(), nil
}

func readBatchInputs(in io.Reader) ([]BatchIn, error) {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	var items []BatchIn
	idx := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		idx++
		var it BatchIn
		if err := json.Unmarshal([]byte(line), &it); err != nil {
			return nil, fmt.Errorf("line %d: invalid JSONL (%w)", idx, err)
		}
		if it.ID == "" {
			it.ID = fmt.Sprintf("%d", idx)
		}
		items = append(items, it)
	}
	return items, sc.Err()
}

func runBatchWorker(ctx context.Context, client *http.Client, baseURL, apiKey, model string, ch <-chan BatchIn, out io.Writer, mu *sync.Mutex, totTok *int, totDur *time.Duration, wg *sync.WaitGroup) {
	defer wg.Done()
	for it := range ch {
		var buf bytes.Buffer
		tok, dur, err := ChatStreamAuth(ctx, client, baseURL, apiKey, model, it.Prompt, &buf)
		res := BatchOut{ID: it.ID, Text: buf.String(), Tokens: tok, MS: dur.Milliseconds()}
		if err != nil {
			res.Error = err.Error()
		}
		line, _ := json.Marshal(res)
		mu.Lock()
		*totTok += tok
		*totDur += dur
		_, _ = fmt.Fprintln(out, string(line))
		mu.Unlock()
	}
}
