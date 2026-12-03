// tools.go implements `colabllm doctor` and `colabllm snippet`.
package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

// RunDoctor checks login, quota project, Google Colab API reachability, and local port availability.
func RunDoctor(ctx context.Context, cfg auth.Config, port int) []ui.CheckItem {
	if port <= 0 {
		port = 18100
	}
	loginCheck, creds, ok := checkAuth(ctx, cfg)
	return []ui.CheckItem{
		loginCheck,
		checkQuotaProject(creds, ok),
		checkColabAPI(ctx, cfg.HTTPClient),
		checkPort(port),
	}
}

func checkAuth(ctx context.Context, cfg auth.Config) (ui.CheckItem, auth.Credentials, bool) {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	creds, err := auth.GetCredentials(cctx, cfg)
	if err != nil {
		return ui.CheckItem{Name: "LOGIN", Status: "WARN", Detail: "not signed in yet", Fix: "run: colabllm login"}, auth.Credentials{}, false
	}
	return ui.CheckItem{Name: "LOGIN", Status: "OK", Detail: "signed in"}, creds, true
}

func checkQuotaProject(creds auth.Credentials, signedIn bool) ui.CheckItem {
	if creds.QuotaProject != "" {
		return ui.CheckItem{Name: "QUOTA PROJ", Status: "OK", Detail: creds.QuotaProject}
	}
	if !signedIn {
		return ui.CheckItem{Name: "QUOTA PROJ", Status: "INFO", Detail: "checked after sign-in"}
	}
	return ui.CheckItem{Name: "QUOTA PROJ", Status: "WARN", Detail: "not set", Fix: "set COLAB_QUOTA_PROJECT=<id> or pass --project"}
}

func checkColabAPI(ctx context.Context, client *http.Client) ui.CheckItem {
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second}
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodHead, colab.DefaultBaseURL, nil)
	if err != nil {
		return ui.CheckItem{Name: "COLAB API", Status: "FAIL", Detail: err.Error()}
	}
	resp, err := client.Do(req)
	if err != nil {
		return ui.CheckItem{Name: "COLAB API", Status: "FAIL", Detail: shortNetErr(err), Fix: "check your internet connection or proxy"}
	}
	resp.Body.Close()
	return ui.CheckItem{Name: "COLAB API", Status: "OK", Detail: "connected (" + colab.DefaultBaseURL + ")"}
}

func shortNetErr(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "x509"), strings.Contains(msg, "tls"):
		return "TLS check failed (check system certs or proxy)"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return "connection timed out"
	case strings.Contains(msg, "no such host"):
		return "cannot reach host (check internet connection)"
	}
	r := []rune(err.Error())
	if len(r) > 55 {
		return string(r[:52]) + "..."
	}
	return err.Error()
}

func checkPort(port int) ui.CheckItem {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return ui.CheckItem{Name: fmt.Sprintf("PORT %d", port), Status: "WARN", Detail: addr + " already in use", Fix: "use --port <number>"}
	}
	_ = ln.Close()
	return ui.CheckItem{Name: fmt.Sprintf("PORT %d", port), Status: "OK", Detail: addr + " available"}
}

// Snippet builds copy-paste env/CLI setup lines for coding tools.
func Snippet(modelID, tool, shell string, port int) (string, []string, error) {
	if port <= 0 {
		port = 18100
	}
	sh, err := resolveShell(shell)
	if err != nil {
		return "", nil, err
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "claude", "claude-code":
		return "CLAUDE CODE", claudeLines(sh, base, modelID), nil
	case "codex":
		return "CODEX", openaiLines(sh, base, modelID, "codex --model "), nil
	case "opencode":
		return "OPENCODE", openaiLines(sh, base, modelID, "opencode -m "), nil
	case "all", "":
		var lines []string
		lines = append(lines, "# Claude Code")
		lines = append(lines, claudeLines(sh, base, modelID)...)
		lines = append(lines, "", "# Codex")
		lines = append(lines, openaiLines(sh, base, modelID, "codex --model ")...)
		lines = append(lines, "", "# OpenCode")
		lines = append(lines, openaiLines(sh, base, modelID, "opencode -m ")...)
		return "ALL TOOLS", lines, nil
	default:
		return "", nil, fmt.Errorf("unknown tool %q (choose: claude, codex, opencode, or all)", tool)
	}
}

func resolveShell(shell string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(shell))
	if s == "" {
		if runtime.GOOS == "windows" {
			return "pwsh", nil
		}
		return "sh", nil
	}
	if s != "sh" && s != "pwsh" {
		return "", fmt.Errorf("unknown shell %q (choose: sh or pwsh)", shell)
	}
	return s, nil
}

func envLine(shell, key, val string) string {
	if shell == "pwsh" {
		return fmt.Sprintf("$env:%s=%q", key, val)
	}
	return fmt.Sprintf("export %s=%s", key, val)
}

func claudeLines(shell, base, modelID string) []string {
	return []string{envLine(shell, "ANTHROPIC_BASE_URL", base), envLine(shell, "ANTHROPIC_AUTH_TOKEN", "colabllm"), envLine(shell, "ANTHROPIC_MODEL", modelID), "claude"}
}

func openaiLines(shell, base, modelID, cmdPrefix string) []string {
	return []string{envLine(shell, "OPENAI_BASE_URL", base+"/v1"), envLine(shell, "OPENAI_API_KEY", "colabllm"), cmdPrefix + modelID}
}
