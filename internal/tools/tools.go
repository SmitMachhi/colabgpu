// tools.go implements `colabllm doctor` and `colabllm snippet`.
package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

// RunDoctor checks auth, Colab API reachability, ssh, gcloud, and local port availability.
func RunDoctor(ctx context.Context, cfg auth.Config, port int) []ui.CheckItem {
	return []ui.CheckItem{
		checkAuth(ctx, cfg),
		checkColabAPI(ctx, cfg.HTTPClient),
		checkBinary("SSH", "ssh", "install OpenSSH client for local tunneling"),
		checkBinary("GCLOUD", "gcloud", "optional: install Google Cloud CLI for ADC login"),
		checkPort(port),
	}
}

func checkAuth(ctx context.Context, cfg auth.Config) ui.CheckItem {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if _, err := auth.GetAccessToken(cctx, cfg); err != nil {
		return ui.CheckItem{
			Name: "AUTH", Status: "WARN",
			Detail: "no cached OAuth token or gcloud ADC found",
			Fix:    "colabllm login (or gcloud auth application-default login)",
		}
	}
	return ui.CheckItem{Name: "AUTH", Status: "OK", Detail: "access token ready"}
}

func checkColabAPI(ctx context.Context, client *http.Client) ui.CheckItem {
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second}
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodHead, "https://colab.pa.googleapis.com", nil)
	if err != nil {
		return ui.CheckItem{Name: "COLAB API", Status: "FAIL", Detail: err.Error()}
	}
	resp, err := client.Do(req)
	if err != nil {
		return ui.CheckItem{
			Name: "COLAB API", Status: "FAIL",
			Detail: err.Error(),
			Fix:    "check internet / proxy access to colab.pa.googleapis.com",
		}
	}
	resp.Body.Close()
	return ui.CheckItem{Name: "COLAB API", Status: "OK", Detail: fmt.Sprintf("reachable (HTTP %d)", resp.StatusCode)}
}

func checkBinary(label, bin, fix string) ui.CheckItem {
	path, err := exec.LookPath(bin)
	if err != nil {
		return ui.CheckItem{Name: label, Status: "WARN", Detail: bin + " not found in PATH", Fix: fix}
	}
	return ui.CheckItem{Name: label, Status: "OK", Detail: path}
}

func checkPort(port int) ui.CheckItem {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return ui.CheckItem{Name: fmt.Sprintf("PORT %d", port), Status: "WARN", Detail: addr + " in use", Fix: "pass --port <other>"}
	}
	_ = ln.Close()
	return ui.CheckItem{Name: fmt.Sprintf("PORT %d", port), Status: "OK", Detail: addr + " free"}
}

// Snippet builds copy-paste env/CLI setup lines for coding harnesses.
func Snippet(modelID, tool string, port int) (string, []string, error) {
	if port <= 0 {
		port = 18100
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "claude", "claude-code":
		return "CLAUDE CODE", []string{
			"ANTHROPIC_BASE_URL=" + base,
			"ANTHROPIC_AUTH_TOKEN=colabllm",
			"ANTHROPIC_MODEL=" + modelID,
			"claude",
		}, nil
	case "codex":
		return "CODEX", []string{
			"OPENAI_BASE_URL=" + base + "/v1",
			"OPENAI_API_KEY=colabllm",
			"codex --model " + modelID,
		}, nil
	case "opencode":
		return "OPENCODE", []string{
			"OPENAI_BASE_URL=" + base + "/v1",
			"OPENAI_API_KEY=colabllm",
			"opencode -m " + modelID,
		}, nil
	case "all", "":
		return "ALL HARNESSES", []string{
			"# Claude Code",
			"ANTHROPIC_BASE_URL=" + base + " ANTHROPIC_AUTH_TOKEN=colabllm",
			"ANTHROPIC_MODEL=" + modelID + " claude",
			"# Codex",
			"OPENAI_BASE_URL=" + base + "/v1 OPENAI_API_KEY=colabllm",
			"codex --model " + modelID,
			"# OpenCode",
			"OPENAI_BASE_URL=" + base + "/v1 OPENAI_API_KEY=colabllm",
			"opencode -m " + modelID,
		}, nil
	default:
		return "", nil, fmt.Errorf("unknown tool %q (use claude, codex, opencode, or all)", tool)
	}
}
