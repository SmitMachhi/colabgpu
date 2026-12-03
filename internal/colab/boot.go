// boot.go builds remote runner commands and boots models over Colab terminals or kernels.
package colab

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

//go:embed boot_llama.py
var bootLlamaPy []byte

type BootConfig struct {
	HTTP         *http.Client
	PollInterval time.Duration
	RemotePort   int
	Progress     io.Writer
}

// BuildBootCommand resolves a Hugging Face repo ID and runner (llama, ollama, vllm) to a loopback-only Colab command.
func BuildBootCommand(modelID, runner string, ctxLen int) (runnerName, remoteModel, cmd string) {
	if ctxLen < 32768 {
		ctxLen = 32768
	}
	id := strings.TrimSpace(modelID)
	switch strings.ToLower(strings.TrimSpace(runner)) {
	case "ollama":
		tag := id
		if !strings.Contains(tag, ":") && strings.Contains(tag, "/") && !strings.HasPrefix(tag, "hf.co/") {
			tag = "hf.co/" + tag
		}
		c := fmt.Sprintf("command -v ollama >/dev/null || curl -fsSL https://ollama.com/install.sh | sh; OLLAMA_HOST=127.0.0.1:8000 OLLAMA_CONTEXT_LENGTH=%d nohup ollama serve >/tmp/ollama.log 2>&1 & sleep 3; OLLAMA_HOST=127.0.0.1:8000 ollama pull %s", ctxLen, tag)
		return "ollama", tag, c
	case "vllm":
		c := fmt.Sprintf("command -v vllm >/dev/null || pip install -q vllm; vllm serve %s --host 127.0.0.1 --port 8000 --max-model-len %d", id, ctxLen)
		return "vllm", id, c
	default:
		b64 := base64.StdEncoding.EncodeToString(bootLlamaPy)
		escID := strings.ReplaceAll(id, "'", `'"'"'`)
		c := fmt.Sprintf("python3 -u -c \"import base64,sys; exec(base64.b64decode('%s'))\" '%s' %d 8000", b64, escID, ctxLen)
		return "llama.cpp", id, c
	}
}

// Bootstrap launches remoteCmd in Colab (terminal or kernel fallback) and waits for /v1/models readiness.
func Bootstrap(ctx context.Context, conn ConnectionInfo, remoteCmd string, cfg BootConfig) (bool, error) {
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, Transport: envTransport()}
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = 2 * time.Second
	}
	rport := cfg.RemotePort
	if rport <= 0 {
		rport = 8000
	}
	if err := launchRemoteCommand(ctx, client, conn, remoteCmd); err != nil {
		return false, err
	}
	return waitReadyAndTail(ctx, client, conn, rport, poll, cfg.Progress)
}

func launchRemoteCommand(ctx context.Context, client *http.Client, conn ConnectionInfo, remoteCmd string) error {
	payload, err := buildStdinPayload(remoteCmd)
	if err != nil {
		return err
	}
	termName, err := createTerminal(ctx, client, conn)
	if err == nil {
		if werr := sendTerminalFrame(ctx, conn, termName, payload); werr == nil {
			return nil
		}
	}
	return startViaKernel(ctx, client, conn, buildWrappedShell(remoteCmd))
}

func buildWrappedShell(remoteCmd string) string {
	esc := strings.ReplaceAll(strings.TrimSpace(remoteCmd), "'", `'"'"'`)
	return fmt.Sprintf("rm -f /tmp/colabllm.log; touch /tmp/colabllm.log; [ -d /content ] && ln -sf /tmp/colabllm.log /content/.colabllm.log; (%s) >>/tmp/colabllm.log 2>&1; echo COLABLLM_EXIT:$? >>/tmp/colabllm.log", esc)
}

func buildStdinPayload(remoteCmd string) ([]byte, error) {
	line := "nohup sh -c '" + strings.ReplaceAll(buildWrappedShell(remoteCmd), "'", `'"'"'`) + "' >/dev/null 2>&1 &\n"
	return json.Marshal([]string{"stdin", line})
}

func createTerminal(ctx context.Context, client *http.Client, conn ConnectionInfo) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(conn.URL), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/terminals?authuser=0", http.NoBody)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-Colab-Client-Agent", "colab-cli")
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
