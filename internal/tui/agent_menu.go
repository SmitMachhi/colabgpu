// agent_menu.go renders the 5-row post-deploy Launch agent submenu cleanly.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"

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

// RenderDeployed draws Step 3 of 3: hairline credential card + 5-action menu.
func RenderDeployed(w io.Writer, info colab.ProxyInfo, cursor int, openCodeNote, envCmd string) {
	var b bytes.Buffer
	b.WriteByte('\n')
	writeCardBox(&b, fmt.Sprintf("%s · %s", truncName(info.Model, 44), catalog.ChipDisplayName(info.GPU)), deployedCardLines(info))
	b.WriteByte('\n')
	opt0 := "Launch agent > (pi · claude · codex)"
	if msg, ok := strings.CutPrefix(openCodeNote, "install:pi|"); ok {
		fmt.Fprintf(&b, "  \x1b[32mConnected:\x1b[0m %s\n  \x1b[32mTrust CA:\x1b[0m  %s\n  \x1b[33mPress Enter again to install pi now (pi.dev)\x1b[0m\n\n", msg, envCmd)
		opt0 = "Install & launch pi agent now"
	} else if openCodeNote != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", openCodeNote)
	}
	opts := []string{opt0, "Chat right here", "Switch model on this GPU", "Close app & keep GPU warm", "Stop & delete GPU"}
	for i, lbl := range opts {
		ptr := "  "
		if i == cursor {
			ptr, lbl = "\x1b[1;36m> \x1b[0m", "\x1b[1m"+lbl+"\x1b[0m"
		} else if i >= 2 {
			lbl = "\x1b[2m" + lbl + "\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc keep warm · Ctrl+C delete GPU\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func deployedCardLines(info colab.ProxyInfo) []string {
	pqc := info.PQCGroup
	if pqc == "" {
		pqc = "TLS 1.3"
	}
	lines := []string{
		"\x1b[2mBase URL:\x1b[0m  \x1b[36m" + info.BaseURL + "\x1b[0m",
		"\x1b[2mAPI Key:\x1b[0m   " + info.APIKey,
		"\x1b[2mCA Cert:\x1b[0m   \x1b[2m" + info.CACertPath + "\x1b[0m",
		fmt.Sprintf("\x1b[2mTLS:\x1b[0m       \x1b[36mTLS 1.3 · %s · ECDSA P-384 · 30m idle / 2h max\x1b[0m", pqc),
	}
	if info.ContextSize > 0 {
		lines = append(lines, fmt.Sprintf("\x1b[2mContext:\x1b[0m   \x1b[32m%d tokens\x1b[0m", info.ContextSize))
	}
	if info.LastTPS > 0 {
		sp := formatSparkline(info.TPSHistory)
		if sp != "" {
			sp += " "
		}
		lines = append(lines, "\x1b[2mSpeed:\x1b[0m     "+sp+formatTPSBar(info.LastTPS))
	} else if info.Warming {
		lines = append(lines, "\x1b[2mSpeed:\x1b[0m     \x1b[2mwarming…\x1b[0m")
	}
	if cost := formatCUFuel(info.Balance, info.BurnRate); cost != "" {
		lines = append(lines, "\x1b[2mCost:\x1b[0m      "+cost)
	}
	return lines
}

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
