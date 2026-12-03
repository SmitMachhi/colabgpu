// panels.go renders usage, setup prompts, diagnostics, run plans, and tool snippets.
package ui

import (
	"fmt"
	"io"
)

// CheckItem represents one diagnostic result from `colabllm doctor`.
type CheckItem struct {
	Name, Status, Detail, Fix string
}

// RenderUsage prints the CLI help screen.
func RenderUsage(w io.Writer, version string, color bool) {
	p := newPalette(color)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s∿ %sCOLABLLM%s %s%s%s\n", p.Orange, p.White+p.Bold, p.Reset, p.Slate, version, p.Reset)
	fmt.Fprintln(w, "  Run open LLMs on the GPUs in your Google AI plan.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, rule(p))
	fmt.Fprintln(w, "  "+p.Orange+"COMMANDS"+p.Reset)
	cmds := []struct{ cmd, desc string }{
		{"pick    [--gpu ... --dry-run]", "Pick a ranked model and launch it right away"},
		{"status  [--hf] [--gpu ...]", "Show your plan, GPUs, and matching models"},
		{"run     <model> [--gpu ...]", "Start a Colab GPU and serve a model locally"},
		{"stop    [--session name]", "Stop a running Colab GPU session"},
		{"login", "Sign in with Google's official Colab CLI"},
		{"snippet <model> [--tool]", "Print setup for Claude Code, Codex, OpenCode"},
		{"doctor  [--port 18100]", "Check Colab CLI, login, ssh, and local port"},
	}
	for _, c := range cmds {
		fmt.Fprintf(w, "  %s%-30s%s %s\n", p.Cyan, c.cmd, p.Reset, c.desc)
	}
	fmt.Fprintln(w, rule(p))
	fmt.Fprintf(w, "  %sNEXT%s  colabllm status --gpu T4,L4,A100,G4 --cu 200\n\n", p.Orange+p.Bold, p.Reset)
}

// RenderAuthHint prints a clear prompt when `colab` is installed but unauthenticated.
func RenderAuthHint(w io.Writer, color bool) {
	p := newPalette(color)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s∿ %sCOLABLLM · SIGN IN%s\n", p.Orange, p.White+p.Bold, p.Reset)
	fmt.Fprintln(w, rule(p))
	fmt.Fprintln(w, "  You are not signed in yet. Run:")
	fmt.Fprintf(w, "    %scolabllm login%s\n\n", p.Orange, p.Reset)
	fmt.Fprintln(w, "  Or preview offline without signing in:")
	fmt.Fprintf(w, "    %scolabllm status --gpu T4,L4,A100,G4 --cu 200%s\n", p.Slate, p.Reset)
	fmt.Fprintln(w, rule(p))
}

// RenderColabSetup prints how to install Google's official `colab` CLI.
func RenderColabSetup(w io.Writer, isWindows, color bool) {
	p := newPalette(color)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s∿ %sCOLABLLM · INSTALL COLAB CLI%s\n", p.Orange, p.White+p.Bold, p.Reset)
	fmt.Fprintln(w, rule(p))
	fmt.Fprintln(w, "  Live Colab GPUs require Google's official CLI (google-colab-cli):")
	fmt.Fprintf(w, "    %suv tool install google-colab-cli%s   (or: pip install google-colab-cli)\n", p.Cyan, p.Reset)
	fmt.Fprintf(w, "    %scolabllm login%s\n", p.Orange, p.Reset)
	if isWindows {
		fmt.Fprintf(w, "\n  %sWindows note:%s Google's colab CLI runs in WSL (wsl --install -d Ubuntu).\n", p.Amber, p.Reset)
	}
	fmt.Fprintln(w, "\n  Preview models natively offline right now:")
	fmt.Fprintf(w, "    %scolabllm status --gpu T4,L4,A100,G4 --cu 200%s\n", p.Slate, p.Reset)
	fmt.Fprintln(w, rule(p))
}

// RenderRunPlan prints the resolved GPU, runner, local URL, and Colab CLI launch sequence.
func RenderRunPlan(w io.Writer, modelID, gpu, session, runner string, port int, steps []string, dryRun, color bool) {
	p := newPalette(color)
	badge := p.Mint + "[LIVE]" + p.Reset
	if dryRun {
		badge = p.Amber + "[DRY RUN]" + p.Reset
	}
	left := p.Orange + "∿ " + p.White + p.Bold + "COLABLLM · RUN" + p.Reset
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+padRight(left, contentWidth-visibleLen(badge))+badge)
	fmt.Fprintln(w, rule(p))
	fmt.Fprintf(w, "  Model: %s%s%s   GPU: %s%s%s   Runner: %s   Session: %s\n",
		p.White+p.Bold, modelID, p.Reset, p.Cyan, gpu, p.Reset, runner, session)
	fmt.Fprintf(w, "  Local URL: %shttp://127.0.0.1:%d%s\n\n", p.Mint, port, p.Reset)
	for i, s := range steps {
		fmt.Fprintf(w, "  %s%d.%s %s\n", p.Orange, i+1, p.Reset, s)
	}
	fmt.Fprintln(w, rule(p))
}

// RenderDoctor draws the setup check screen with OK/WARN/INFO/FAIL badges.
func RenderDoctor(w io.Writer, checks []CheckItem, color bool) {
	p := newPalette(color)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s∿ %sCOLABLLM · SETUP CHECK%s\n", p.Orange, p.White+p.Bold, p.Reset)
	fmt.Fprintln(w, rule(p))
	for _, ch := range checks {
		fmt.Fprintf(w, "  %s  %s%-12s%s %s\n", statusBadge(p, ch.Status), p.White+p.Bold, ch.Name, p.Reset, ch.Detail)
		if ch.Fix != "" {
			fmt.Fprintf(w, "            %sFIX:%s %s\n", p.Orange, p.Reset, ch.Fix)
		}
	}
	fmt.Fprintln(w, rule(p))
}

func statusBadge(p palette, status string) string {
	switch status {
	case "OK":
		return p.Mint + "[● OK  ]" + p.Reset
	case "WARN":
		return p.Amber + "[▲ WARN]" + p.Reset
	case "INFO":
		return p.Slate + "[· INFO]" + p.Reset
	default:
		return p.Red + "[× FAIL]" + p.Reset
	}
}

// RenderSnippet prints a header followed by raw copy-pasteable shell commands.
func RenderSnippet(w io.Writer, modelID, title string, lines []string, color bool) {
	p := newPalette(color)
	left := fmt.Sprintf("%s∿ %sSETUP · %s%s", p.Orange, p.White+p.Bold, title, p.Reset)
	right := fmt.Sprintf("%s[%s]%s", p.Slate, modelID, p.Reset)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+padRight(left, contentWidth-visibleLen(right))+right)
	fmt.Fprintln(w, rule(p))
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
	fmt.Fprintln(w, rule(p))
}
