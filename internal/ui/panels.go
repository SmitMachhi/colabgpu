// panels.go renders usage, diagnostics, and snippet panels in the TE OLED style.
package ui

import (
	"fmt"
	"io"
)

// CheckItem represents one diagnostic result from `colabllm doctor`.
type CheckItem struct {
	Name, Status, Detail, Fix string
}

// RenderUsage prints the TE-styled CLI help screen.
func RenderUsage(w io.Writer, version string, color bool) {
	p := NewPalette(color)
	c := NewCanvas(24, 3)
	c.DrawAxis()
	c.DrawSine(2.0, 0.4, 0.85)
	wave := c.Lines()

	fmt.Fprintln(w, TopBorder(p, "COLABLLM // "+version, "[OP-FIELD]"))
	cmds := []string{
		p.White + p.Bold + "Run open LLMs on your Google AI Colab GPUs." + p.Reset,
		p.Orange + "status " + p.Reset + " [--gpu G4 --cu 200]   Plan, CU hours & matching models",
		p.Orange + "models " + p.Reset + " [--gpu G4]            List runnable open-weight models",
	}
	for i := 0; i < 3; i++ {
		fmt.Fprintln(w, BoxRow(p, PadRight(p.Cyan+wave[i]+p.Reset, 26)+cmds[i]))
	}
	fmt.Fprintln(w, MidBorder(p, "COMMANDS"))
	more := []struct{ cmd, desc string }{
		{"login   [--oauth-config]", "Sign in with Google OAuth2 PKCE"},
		{"doctor  [--port 18100]", "Check auth, Colab API, ssh, and local port"},
		{"snippet <model> [--tool]", "Print Claude Code, Codex, or OpenCode setup"},
		{"wave    [--fps 24 --sec]", "Play the TE OLED sine oscilloscope"},
		{"version", "Print CLI version (pass --plain for raw ASCII)"},
	}
	for _, m := range more {
		fmt.Fprintln(w, BoxRow(p, fmt.Sprintf("  %s%-25s%s %s", p.Orange, m.cmd, p.Reset, m.desc)))
	}
	fmt.Fprintln(w, BottomBorder(p))
}

// RenderDoctor draws the TE diagnostics bezel with OK/WARN/FAIL badges.
func RenderDoctor(w io.Writer, checks []CheckItem, color bool) {
	p := NewPalette(color)
	fmt.Fprintln(w, TopBorder(p, "COLABLLM // DIAGNOSTICS", "[SYS CHECK]"))
	for _, ch := range checks {
		badge := statusBadge(p, ch.Status)
		fmt.Fprintln(w, BoxRow(p, fmt.Sprintf("%s  %s%-11s%s %s", badge, p.White+p.Bold, ch.Name, p.Reset, trimStr(ch.Detail, 52))))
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

// RenderSnippet frames ready-to-paste harness config lines inside a TE card.
func RenderSnippet(w io.Writer, modelID, title string, lines []string, color bool) {
	p := NewPalette(color)
	fmt.Fprintln(w, TopBorder(p, "SNIPPET // "+title, "["+trimStr(modelID, 22)+"]"))
	for _, line := range lines {
		fmt.Fprintln(w, BoxRow(p, line))
	}
	fmt.Fprintln(w, BottomBorder(p))
}
