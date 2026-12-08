// agent_menu.go renders the 5-row post-deploy Launch agent submenu cleanly.
package tui

import (
	"bytes"
	"fmt"
	"io"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
)

type AgentChoice int

const (
	AgentPickPi AgentChoice = iota
	AgentPickClaude
	AgentPickCodex
	AgentPickEnv
	AgentPickBack
)

// RenderAgentMenu draws the 5-row Launch agent submenu inside alt-screen.
func RenderAgentMenu(w io.Writer, info colab.ProxyInfo, cursor int, note string) {
	var b bytes.Buffer
	b.WriteByte('\n')
	writeCardBox(&b, fmt.Sprintf("%s · %s · Launch agent", truncName(info.Model, 38), catalog.ChipDisplayName(info.GPU)), deployedCardLines(info))
	b.WriteByte('\n')
	if note != "" {
		fmt.Fprintf(&b, "  \x1b[36m%s\x1b[0m\n\n", note)
	}
	opts := []string{
		"Pi (vanilla · writes ~/.pi/agent/models.json)",
		"Claude Code (child env only · zero global edits)",
		"Codex (child env + /v1/responses · zero global edits)",
		"Show export env vars",
		"Back",
	}
	for i, lbl := range opts {
		ptr := "  "
		if i == cursor {
			ptr, lbl = "\x1b[1;36m> \x1b[0m", "\x1b[1m"+lbl+"\x1b[0m"
		} else if i >= 3 {
			lbl = "\x1b[2m" + lbl + "\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter launch · Esc back\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

// PickAgentMenu runs the 5-row agent submenu and returns the chosen action.
func PickAgentMenu(in io.Reader, out io.Writer, info colab.ProxyInfo, note string) AgentChoice {
	cursor, buf := 0, make([]byte, 16)
	for {
		RenderAgentMenu(out, info, cursor, note)
		n, err := in.Read(buf)
		if err != nil || n == 0 {
			return AgentPickBack
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor + 4) % 5
		case KeyDown:
			cursor = (cursor + 1) % 5
		case KeyEnter:
			return AgentChoice(cursor)
		case KeyEsc, KeyLeft, KeyQuit:
			return AgentPickBack
		}
	}
}
