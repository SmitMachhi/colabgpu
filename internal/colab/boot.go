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

//go:embed boot_fetch.py
var bootFetchPy []byte

//go:embed boot_llama.py
var bootLlamaPy []byte

// CombinedBootLlamaPy returns the concatenated boot_fetch.py + boot_llama.py runner script.
func CombinedBootLlamaPy() []byte {
	out := make([]byte, 0, len(bootFetchPy)+1+len(bootLlamaPy))
	out = append(out, bootFetchPy...)
	out = append(out, '\n')
	out = append(out, bootLlamaPy...)
	return out
}

type BootConfig struct {
	HTTP         *http.Client
	PortConn     ConnectionInfo
	PollInterval time.Duration
	RemotePort   int
	WantModel    string
	Progress     io.Writer
	OnEvent      func(BootEvent)
}

// BuildBootCommand resolves a Hugging Face repo ID to a loopback-only llama.cpp Colab command.
func BuildBootCommand(modelID, hfToken string, ctxLen int) (remoteModel, cmd string) {
	fixedSuffix := " fixed"
	if ctxLen <= 0 {
		ctxLen, fixedSuffix = 131072, ""
	}
	id := strings.TrimSpace(modelID)
	b64 := base64.StdEncoding.EncodeToString(CombinedBootLlamaPy())
	escID := strings.ReplaceAll(id, "'", `'"'"'`)
	prefix := ""
	if tok := strings.TrimSpace(hfToken); tok != "" {
		escTok := strings.ReplaceAll(tok, "'", `'"'"'`)
		prefix = fmt.Sprintf("HF_TOKEN='%s' ", escTok)
	}
	c := fmt.Sprintf("%spython3 -u -c \"import base64,sys; exec(base64.b64decode('%s'))\" '%s' %d 8000%s", prefix, b64, escID, ctxLen, fixedSuffix)
	return id, c
}

// Bootstrap launches remoteCmd in Colab (terminal or kernel fallback) and waits for /v1/models readiness.
func Bootstrap(ctx context.Context, conn ConnectionInfo, remoteCmd string, cfg BootConfig) (bool, error) {
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, Transport: envTransport()}
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = time.Second
	}
	rport := cfg.RemotePort
	if rport <= 0 {
		rport = 8000
	}
	if err := launchRemoteCommand(ctx, client, conn, remoteCmd); err != nil {
		return false, err
	}
	return waitReadyAndTail(ctx, client, conn, cfg.PortConn, rport, poll, cfg.WantModel, cfg.Progress, cfg.OnEvent)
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
	return startViaKernel(ctx, client, conn, WrapBootShell(remoteCmd))
}

// WrapBootShell redirects remoteCmd logs to /tmp/colabgpu.log without corrupting shell quotes.
func WrapBootShell(remoteCmd string) string {
	trimmed := strings.TrimSpace(remoteCmd)
	return fmt.Sprintf("rm -f /tmp/colabgpu.log; touch /tmp/colabgpu.log; [ -d /content ] && ln -sf /tmp/colabgpu.log /content/.colabgpu.log; (%s) >>/tmp/colabgpu.log 2>&1; echo COLABGPU_EXIT:$? >>/tmp/colabgpu.log", trimmed)
}

func buildStdinPayload(remoteCmd string) ([]byte, error) {
	b64 := base64.StdEncoding.EncodeToString([]byte(WrapBootShell(remoteCmd)))
	line := fmt.Sprintf("nohup sh -c 'printf %%s %s | base64 -d | sh' >/dev/null 2>&1 &\n", b64)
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
