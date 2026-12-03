// panels.go renders usage, sign-in setup, diagnostics, run plans, and tool snippets.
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
		{"pick    [--claude|--codex]", "Pick model & launch runtime (+ optional CLI tool)"},
		{"status  [--hf] [--gpu ...]", "Show your plan, GPUs, and matching models"},
		{"run     <model> [--claude]", "Boot model on Colab GPU & proxy locally"},
		{"stop    [--runtime name]", "Stop active Colab GPU runtimes"},
		{"login   [--project id]", "Sign in, enable API, and configure quota project"},
		{"snippet <model> [--tool]", "Print setup for Claude Code, Codex, OpenCode"},
		{"doctor  [--port 18100]", "Check login, quota project, Colab API, and port"},
	}
	for _, c := range cmds {
		fmt.Fprintf(w, "  %s%-30s%s %s\n", p.Cyan, c.cmd, p.Reset, c.desc)
	}
	fmt.Fprintln(w, rule(p))
	fmt.Fprintf(w, "  %sNEXT%s  colabllm --claude\n\n", p.Orange+p.Bold, p.Reset)
}

// RenderAuthHint prints a clear prompt when running unauthenticated.
func RenderAuthHint(w io.Writer, color bool) {
	p := newPalette(color)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s∿ %sCOLABLLM · SIGN IN%s\n", p.Orange, p.White+p.Bold, p.Reset)
	fmt.Fprintln(w, rule(p))
	fmt.Fprintln(w, "  You are not signed in yet. Run:")
	fmt.Fprintf(w, "    %scolabllm login%s\n\n", p.Orange, p.Reset)
	fmt.Fprintln(w, "  Or preview models offline without signing in:")
	fmt.Fprintf(w, "    %scolabllm status --gpu T4,L4,A100,G4 --cu 200%s\n", p.Slate, p.Reset)
	fmt.Fprintln(w, rule(p))
}

// RenderLoginSetup prints Google Cloud / OAuth setup when no ADC or OAuth client exists.
func RenderLoginSetup(w io.Writer, oauthPath string, color bool) {
	p := newPalette(color)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s∿ %sCOLABLLM · SIGN IN SETUP%s\n", p.Orange, p.White+p.Bold, p.Reset)
	fmt.Fprintln(w, rule(p))
	fmt.Fprintln(w, "  Enable Google's official Colab API once using either option:")
	fmt.Fprintf(w, "  %s1.%s Via Google Cloud CLI (recommended):\n", p.Orange, p.Reset)
	fmt.Fprintf(w, "     %sgcloud services enable colaboratory.googleapis.com --project YOUR_PROJECT_ID%s\n", p.Cyan, p.Reset)
	fmt.Fprintf(w, "     %sgcloud auth application-default login --scopes=openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory%s\n", p.Cyan, p.Reset)
	fmt.Fprintf(w, "     %sgcloud auth application-default set-quota-project YOUR_PROJECT_ID%s\n\n", p.Cyan, p.Reset)
	fmt.Fprintf(w, "  %s2.%s Or save your OAuth Desktop JSON to:\n", p.Orange, p.Reset)
	fmt.Fprintf(w, "     %s%s%s\n", p.Slate, oauthPath, p.Reset)
	fmt.Fprintln(w, "     Then run: colabllm login --project YOUR_PROJECT_ID")
	fmt.Fprintln(w, rule(p))
}

// RenderRunPlan prints the resolved GPU, runner, local URL, and official Colab API steps.
func RenderRunPlan(w io.Writer, modelID, gpu, runner string, port int, steps []string, dryRun, color bool) {
	p := newPalette(color)
	badge := p.Mint + "[LIVE]" + p.Reset
	if dryRun {
		badge = p.Amber + "[DRY RUN]" + p.Reset
	}
	left := p.Orange + "∿ " + p.White + p.Bold + "COLABLLM · RUN" + p.Reset
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+padRight(left, contentWidth-visibleLen(badge))+badge)
	fmt.Fprintln(w, rule(p))
	fmt.Fprintf(w, "  Model: %s%s%s   GPU: %s%s%s   Runner: %s\n",
		p.White+p.Bold, modelID, p.Reset, p.Cyan, gpu, p.Reset, runner)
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
