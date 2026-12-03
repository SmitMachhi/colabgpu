// tools.go implements `colabllm doctor` and `colabllm snippet`.
package tools

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

// RunDoctor checks Google's `colab` CLI, sign-in status, ssh, and local port availability.
func RunDoctor(ctx context.Context, port int) []ui.CheckItem {
	if port <= 0 {
		port = 18100
	}
	cliCheck, c := checkColabCLI()
	return []ui.CheckItem{
		cliCheck,
		checkAccount(ctx, c),
		checkBinary("SSH", "ssh", "install OpenSSH to connect to Colab GPUs"),
		checkPort(port),
	}
}

func checkColabCLI() (ui.CheckItem, *colab.Client) {
	c, err := colab.NewClient()
	if err != nil {
		fix := "uv tool install google-colab-cli"
		if runtime.GOOS == "windows" {
			fix = "install in WSL: uv tool install google-colab-cli (macOS/Linux/WSL)"
		}
		return ui.CheckItem{Name: "COLAB CLI", Status: "FAIL", Detail: "not installed", Fix: fix}, nil
	}
	return ui.CheckItem{Name: "COLAB CLI", Status: "OK", Detail: c.Bin}, c
}

func checkAccount(ctx context.Context, c *colab.Client) ui.CheckItem {
	if c == nil {
		return ui.CheckItem{Name: "ACCOUNT", Status: "INFO", Detail: "install colab CLI first"}
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	st, err := c.FetchUsage(cctx)
	if err != nil {
		return ui.CheckItem{Name: "ACCOUNT", Status: "WARN", Detail: "not signed in yet", Fix: "run: colabllm login"}
	}
	return ui.CheckItem{Name: "ACCOUNT", Status: "OK", Detail: fmt.Sprintf("%.1f CU remaining", st.Balance)}
}

func checkBinary(label, bin, fix string) ui.CheckItem {
	path, err := exec.LookPath(bin)
	if err != nil {
		return ui.CheckItem{Name: label, Status: "WARN", Detail: "not installed", Fix: fix}
	}
	return ui.CheckItem{Name: label, Status: "OK", Detail: path}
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
	return []string{
		envLine(shell, "ANTHROPIC_BASE_URL", base),
		envLine(shell, "ANTHROPIC_AUTH_TOKEN", "colabllm"),
		envLine(shell, "ANTHROPIC_MODEL", modelID),
		"claude",
	}
}

func openaiLines(shell, base, modelID, cmdPrefix string) []string {
	return []string{
		envLine(shell, "OPENAI_BASE_URL", base+"/v1"),
		envLine(shell, "OPENAI_API_KEY", "colabllm"),
		cmdPrefix + modelID,
	}
}
