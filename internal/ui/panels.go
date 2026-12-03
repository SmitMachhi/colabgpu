// panels.go renders usage, sign-in hint, setup check, and tool snippets.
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
		{"status  [--hf] [--gpu ...]", "Show your plan, GPUs, and matching models"},
		{"login   [--oauth-config]", "Sign in with your Google account"},
		{"snippet <model> [--tool]", "Print setup for Claude Code, Codex, OpenCode"},
		{"doctor  [--port 18100]", "Check login, connection, and local setup"},
		{"version", "Show version"},
	}
	for _, c := range cmds {
		fmt.Fprintf(w, "  %s%-28s%s %s\n", p.Cyan, c.cmd, p.Reset, c.desc)
	}
	fmt.Fprintln(w, rule(p))
	fmt.Fprintf(w, "  %sNEXT%s  colabllm status --gpu T4,L4,A100,G4 --cu 200\n\n", p.Orange+p.Bold, p.Reset)
}

// RenderAuthHint prints a clear prompt when `status` runs unauthenticated.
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

// RenderLoginSetup prints Google sign-in options when no OAuth client file exists.
func RenderLoginSetup(w io.Writer, oauthPath string, color bool) {
	p := newPalette(color)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s∿ %sCOLABLLM · SIGN IN SETUP%s\n", p.Orange, p.White+p.Bold, p.Reset)
	fmt.Fprintln(w, rule(p))
	fmt.Fprintln(w, "  Sign in using either method:")
	fmt.Fprintf(w, "  %s1.%s Sign in via gcloud:\n", p.Orange, p.Reset)
	fmt.Fprintf(w, "     %sgcloud auth application-default login --scopes=openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory%s\n\n", p.Cyan, p.Reset)
	fmt.Fprintf(w, "  %s2.%s Or save a Google OAuth Desktop JSON to:\n", p.Orange, p.Reset)
	fmt.Fprintf(w, "     %s%s%s\n", p.Slate, oauthPath, p.Reset)
	fmt.Fprintln(w, "     Then run: colabllm login")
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
