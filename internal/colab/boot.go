// boot.go builds remote runner commands (>=32K context) and boots models over Colab Jupyter terminals.
package colab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

type BootConfig struct {
	HTTP         *http.Client
	PollInterval time.Duration
	RemotePort   int
}

// BuildBootCommand resolves a model ID and runner (ollama, llama, vllm) to a loopback-only Colab command.
func BuildBootCommand(modelID, runner string, ctxLen int) (runnerName, remoteModel, cmd string) {
	if ctxLen < 32768 {
		ctxLen = 32768
	}
	ollamaTag, hfRepo := strings.TrimSpace(modelID), strings.TrimSpace(modelID)
	if m, ok := catalog.LookupModel(modelID); ok {
		ollamaTag, hfRepo = m.OllamaTag, m.HFRepo
		if m.ContextK*1024 > ctxLen {
			ctxLen = m.ContextK * 1024
		}
	}
	switch strings.ToLower(strings.TrimSpace(runner)) {
	case "llama", "llama.cpp":
		return "llama.cpp", hfRepo, fmt.Sprintf("llama-server -hf %s --host 127.0.0.1 --port 8000 -c %d --jinja", hfRepo, ctxLen)
	case "vllm":
		c := fmt.Sprintf("command -v vllm >/dev/null || pip install -q vllm; vllm serve %s --host 127.0.0.1 --port 8000 --max-model-len %d", hfRepo, ctxLen)
		return "vllm", hfRepo, c
	default:
		if !strings.Contains(ollamaTag, ":") && strings.Contains(ollamaTag, "/") && !strings.HasPrefix(ollamaTag, "hf.co/") {
			ollamaTag = "hf.co/" + ollamaTag
		}
		c := fmt.Sprintf(
			"command -v ollama >/dev/null || curl -fsSL https://ollama.com/install.sh | sh; OLLAMA_HOST=127.0.0.1:8000 OLLAMA_CONTEXT_LENGTH=%d nohup ollama serve >/tmp/ollama.log 2>&1 & sleep 3; OLLAMA_HOST=127.0.0.1:8000 ollama pull %s",
			ctxLen, ollamaTag,
		)
		return "ollama", ollamaTag, c
	}
}

// Bootstrap opens a Colab terminal, launches remoteCmd, and waits for port 8000 /v1/models readiness.
func Bootstrap(ctx context.Context, conn ConnectionInfo, remoteCmd string, cfg BootConfig) error {
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = 2 * time.Second
	}
	rport := cfg.RemotePort
	if rport <= 0 {
		rport = 8000
	}
	termName, err := createTerminal(ctx, client, conn)
	if err != nil {
		return err
	}
	payload, err := buildStdinPayload(remoteCmd)
	if err != nil {
		return err
	}
	if err := sendTerminalFrame(ctx, conn, termName, payload); err != nil {
		return err
	}
	proxyURL, err := PortProxyURL(conn.URL, rport)
	if err != nil {
		return err
	}
	return waitReady(ctx, client, strings.TrimRight(proxyURL, "/")+"/v1/models", conn.Token, poll)
}

func buildStdinPayload(remoteCmd string) ([]byte, error) {
	esc := strings.ReplaceAll(strings.TrimSpace(remoteCmd), "'", `'"'"'`)
	line := fmt.Sprintf("nohup sh -c '%s' >/tmp/colabllm.log 2>&1 &\n", esc)
	return json.Marshal([]string{"stdin", line})
}

func createTerminal(ctx context.Context, client *http.Client, conn ConnectionInfo) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(conn.URL), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/terminals", http.NoBody)
	if err != nil {
		return "", err
	}
	if conn.Token != "" {
		req.Header.Set("X-Colab-Runtime-Proxy-Token", conn.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("create terminal: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("POST /api/terminals HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.Name) == "" {
		return "", fmt.Errorf("decode terminal name from %q", string(raw))
	}
	return out.Name, nil
}

func waitReady(ctx context.Context, client *http.Client, readyURL, token string, poll time.Duration) error {
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, readyURL, nil)
		if err != nil {
			return err
		}
		if token != "" {
			req.Header.Set("X-Colab-Runtime-Proxy-Token", token)
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("cancelled waiting for remote model readiness")
		case <-time.After(poll):
		}
	}
}
