// launch.go resolves tool flags and launches Claude Code, Codex, or OpenCode pointed at the local proxy.
package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// ResolveToolFlag validates --tool / --claude / --codex / --opencode without allowing conflicts.
func ResolveToolFlag(toolFlag string, claude, codex, opencode bool) (string, error) {
	var picked []string
	if t := strings.ToLower(strings.TrimSpace(toolFlag)); t != "" {
		if t == "claude-code" {
			t = "claude"
		}
		if t != "claude" && t != "codex" && t != "opencode" {
			return "", fmt.Errorf("unknown tool %q (choose: claude, codex, or opencode)", toolFlag)
		}
		picked = append(picked, t)
	}
	if claude {
		picked = append(picked, "claude")
	}
	if codex {
		picked = append(picked, "codex")
	}
	if opencode {
		picked = append(picked, "opencode")
	}
	if len(picked) > 1 {
		return "", errors.New("choose at most one of --tool, --claude, --codex, --opencode")
	}
	if len(picked) == 0 {
		return "", nil
	}
	return picked[0], nil
}

// ToolCommand returns the CLI binary, arguments, and proxy env vars for the chosen coding tool.
func ToolCommand(modelID, tool string, port int) (bin string, args, env []string, err error) {
	if port <= 0 {
		port = 18100
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "claude", "claude-code":
		env = []string{
			"ANTHROPIC_BASE_URL=" + base,
			"ANTHROPIC_AUTH_TOKEN=colabllm",
			"ANTHROPIC_MODEL=" + modelID,
		}
		return "claude", nil, env, nil
	case "codex":
		env = []string{"OPENAI_BASE_URL=" + base + "/v1", "OPENAI_API_KEY=colabllm"}
		return "codex", []string{"--model", modelID}, env, nil
	case "opencode":
		env = []string{"OPENAI_BASE_URL=" + base + "/v1", "OPENAI_API_KEY=colabllm"}
		return "opencode", []string{"-m", modelID}, env, nil
	default:
		return "", nil, nil, fmt.Errorf("unknown tool %q (choose: claude, codex, or opencode)", tool)
	}
}

// LaunchTool runs the configured coding CLI with loopback proxy env vars attached.
func LaunchTool(ctx context.Context, modelID, tool string, port int, in io.Reader, out, errOut io.Writer) error {
	bin, args, extraEnv, err := ToolCommand(modelID, tool, port)
	if err != nil {
		return err
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("%s not found in PATH (install it or run: colabllm snippet %s --tool %s)", bin, modelID, tool)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), extraEnv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
	return cmd.Run()
}
