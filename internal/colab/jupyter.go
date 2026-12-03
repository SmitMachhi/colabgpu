// jupyter.go boots the model runner inside a Colab runtime via Jupyter Terminals and polls readiness.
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
)

// BootstrapConfig controls Jupyter model auto-boot polling and HTTP behavior.
type BootstrapConfig struct {
	HTTP         *http.Client
	PollInterval time.Duration
	RemotePort   int
}

// BootstrapModel starts remoteCmd in a background runtime terminal and waits until /v1/models responds 200.
func BootstrapModel(ctx context.Context, conn ConnectionInfo, remoteCmd string, cfg BootstrapConfig) error {
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = 2 * time.Second
	}
	remotePort := cfg.RemotePort
	if remotePort <= 0 {
		remotePort = 8000
	}
	termName, err := createTerminal(ctx, client, conn)
	if err != nil {
		return err
	}
	payload, err := buildTerminalStdinPayload(remoteCmd)
	if err != nil {
		return err
	}
	if err := sendTerminalFrame(ctx, conn, termName, payload); err != nil {
		return err
	}
	proxyURL, err := PortProxyURL(conn.URL, remotePort)
	if err != nil {
		return err
	}
	return waitForModelReady(ctx, client, strings.TrimRight(proxyURL, "/")+"/v1/models", conn.Token, poll)
}

func buildTerminalStdinPayload(remoteCmd string) ([]byte, error) {
	escaped := strings.ReplaceAll(strings.TrimSpace(remoteCmd), "'", `'"'"'`)
	line := fmt.Sprintf("nohup sh -c '%s' >/tmp/colabllm.log 2>&1 &\n", escaped)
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
		return "", fmt.Errorf("create runtime terminal: %w", err)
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

func waitForModelReady(ctx context.Context, client *http.Client, readyURL, token string, poll time.Duration) error {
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
			return errors.New("cancelled waiting for remote model server to become ready")
		case <-time.After(poll):
		}
	}
}
