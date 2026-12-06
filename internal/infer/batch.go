// batch.go runs concurrent JSONL batch inference over OpenAI /v1/chat/completions.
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

// RunBatchInputs executes pre-parsed BatchIn items across concurrent workers.
func RunBatchInputs(ctx context.Context, client *http.Client, baseURL, apiKey, model string, jobs int, items []BatchIn, out io.Writer) float64 {
	if jobs <= 0 {
		jobs = 4
	}
	if len(items) == 0 {
		return 0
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
		return 0
	}
	return float64(totalTokens) / totalDur.Seconds()
}

// ReadBatchInputs parses JSONL batch lines before runtime provisioning.
func ReadBatchInputs(in io.Reader) ([]BatchIn, error) {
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
		st, err := ChatStreamStats(ctx, client, baseURL, apiKey, model, it.Prompt, &buf, false)
		res := BatchOut{ID: it.ID, Text: buf.String(), Tokens: st.Tokens, MS: st.Total.Milliseconds()}
		if err != nil {
			res.Error = err.Error()
		}
		line, _ := json.Marshal(res)
		mu.Lock()
		*totTok += st.Tokens
		*totDur += st.Total
		_, _ = fmt.Fprintln(out, string(line))
		mu.Unlock()
	}
}
