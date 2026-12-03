// panels.go renders usage, auth hints, diagnostics, and snippets.
package ui

import (
	"fmt"
	"io"
	"strings"
)

// CheckItem represents one diagnostic result from `colabllm doctor`.
type CheckItem struct {
	Name, Status, Detail, Fix string
}

// RenderUsage prints the CLI help screen.
func RenderUsage(w io.Writer, version string, color bool) {
	p := NewPalette(color)
	c := NewCanvas(20, 3)
	c.DrawAxis()
	c.DrawSine(2.0, 0.4, 0.85)
	wave := c.Lines()

	fmt.Fprintln(w, TopBorder(p, "COLABLLM "+version, ""))
	cmds := []string{
		p.White + p.Bold + "Run open LLMs on the GPUs in your Google AI plan." + p.Reset,
		p.Orange + "status " + p.Reset + "[--gpu G4 --cu 200]  Preview GPUs & models",
		p.Orange + "status " + p.Reset + "[--all]              Show all models",
	}
	for i := 0; i < 3; i++ {
		fmt.Fprintln(w, BoxRow(p, PadRight(p.Cyan+wave[i]+p.Reset, 22)+cmds[i]))
	}
	fmt.Fprintln(w, MidBorder(p, "COMMANDS"))
	more := []struct{ cmd, desc string }{
		{"login   [--oauth-config]", "Sign in with your Google account"},
		{"snippet <model> [--tool]", "Print setup for Claude Code, Codex, OpenCode"},
		{"doctor  [--port 18100]", "Check login, connection, and local setup"},
		{"version", "Show version"},
	}
	for _, m := range more {
		fmt.Fprintln(w, BoxRow(p, fmt.Sprintf("  %s%-25s%s %s", p.Orange, m.cmd, p.Reset, m.desc)))
	}
	fmt.Fprintln(w, BottomBorder(p))
}

// RenderAuthHint prints a clear prompt when `status` runs unauthenticated.
func RenderAuthHint(w io.Writer, color bool) {
	p := NewPalette(color)
	fmt.Fprintln(w, TopBorder(p, "SIGN IN", ""))
	fmt.Fprintln(w, BoxRow(p, "You are not signed in yet. Run:"))
	fmt.Fprintln(w, BoxRow(p, fmt.Sprintf("  %scolabllm login%s", p.Orange, p.Reset)))
	fmt.Fprintln(w, BoxRow(p, "Or preview offline without signing in:"))
	fmt.Fprintln(w, BoxRow(p, p.Slate+"  colabllm status --gpu T4,L4,A100,G4 --cu 200"+p.Reset))
	fmt.Fprintln(w, BottomBorder(p))
}

// RenderDoctor draws the setup check screen with OK/WARN/FAIL badges.
func RenderDoctor(w io.Writer, checks []CheckItem, color bool) {
	p := NewPalette(color)
	fmt.Fprintln(w, TopBorder(p, "SETUP CHECK", ""))
	for _, ch := range checks {
		badge := statusBadge(p, ch.Status)
		fmt.Fprintln(w, BoxRow(p, fmt.Sprintf("%s  %s%-12s%s %s", badge, p.White+p.Bold, ch.Name, p.Reset, trimStr(ch.Detail, 51))))
		if ch.Fix != "" {
			fmt.Fprintln(w, BoxRow(p, fmt.Sprintf("          %sFIX:%s %s", p.Orange, p.Reset, trimStr(ch.Fix, 58))))
		}
	}
	fmt.Fprintln(w, BottomBorder(p))
}

func statusBadge(p Palette, status string) string {
	switch status {
	case "OK":
		return p.Mint + "[● OK  ]" + p.Reset
	case "WARN":
		return p.Amber + "[▲ WARN]" + p.Reset
	default:
		return p.Red + "[× FAIL]" + p.Reset
	}
}

// RenderSnippet prints a header followed by raw copy-pasteable shell commands.
func RenderSnippet(w io.Writer, modelID, title string, lines []string, color bool) {
	p := NewPalette(color)
	fmt.Fprintln(w, TopBorder(p, "SETUP · "+title, "["+trimStr(modelID, 22)+"]"))
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
	fmt.Fprintln(w, p.Slate+strings.Repeat("─", boxWidth+2)+p.Reset)
}
