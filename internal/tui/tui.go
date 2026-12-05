// Package tui implements the 2-screen Spotlight model/GPU picker, PQC endpoint view, and chat prompt.
package tui

import (
	"bytes"
	"io"
	"os"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

type Key int

const (
	KeyNone Key = iota
	KeyUp
	KeyDown
	KeyTab
	KeyEnter
	KeyBackspace
	KeyEsc
	KeyQuit
	KeyChar
)

// DecodeKey converts raw terminal bytes (arrows, Tab, Backspace, Esc, printable ASCII) into a Key.
func DecodeKey(b []byte) (Key, byte) {
	if len(b) == 0 {
		return KeyNone, 0
	}
	switch {
	case bytes.HasPrefix(b, []byte("\x1b[A")), bytes.HasPrefix(b, []byte("\x1bOA")):
		return KeyUp, 0
	case bytes.HasPrefix(b, []byte("\x1b[B")), bytes.HasPrefix(b, []byte("\x1bOB")):
		return KeyDown, 0
	case len(b) == 1 && b[0] == 0x1b:
		return KeyEsc, 0
	case b[0] == '\t':
		return KeyTab, 0
	case b[0] == '\r' || b[0] == '\n':
		return KeyEnter, 0
	case b[0] == 0x7f || b[0] == 0x08:
		return KeyBackspace, 0
	case b[0] == 0x03:
		return KeyQuit, 0
	case b[0] >= 0x20 && b[0] < 0x7f:
		return KeyChar, b[0]
	default:
		return KeyNone, 0
	}
}

// PickModel runs Screen 1: live compute switching (Tab), Spotlight typing/pasting, and model selection.
func PickModel(in *os.File, out io.Writer, sum ComputeSummary, allFits []catalog.ModelFit) (modelID, gpu string, isQuery, quit bool, err error) {
	restore, rerr := enableRawInput(in)
	if rerr != nil {
		return "", sum.SelectedGPU, false, true, rerr
	}
	defer restore()
	defer enterAltScreen(out)()

	query, cursor, buf := "", 0, make([]byte, 256)
	for {
		shown := filterFits(allFits, query)
		if cursor >= len(shown) {
			cursor = 0
		}
		RenderScreen(out, sum, shown, query, cursor, true)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return "", sum.SelectedGPU, false, true, nil
		}
		k, _ := DecodeKey(buf[:n])
		switch k {
		case KeyUp:
			if len(shown) > 0 {
				cursor = (cursor - 1 + len(shown)) % len(shown)
			}
		case KeyDown:
			if len(shown) > 0 {
				cursor = (cursor + 1) % len(shown)
			}
		case KeyTab:
			sum.SelectedGPU = nextGPU(sum.EligibleGPUs, sum.SelectedGPU)
		case KeyBackspace:
			if len(query) > 0 {
				query, cursor = query[:len(query)-1], 0
			}
		case KeyEnter:
			if len(shown) > 0 && (query == "" || !strings.Contains(query, "/")) {
				return shown[cursor].Model.ID, sum.SelectedGPU, false, false, nil
			}
			return strings.TrimSpace(query), sum.SelectedGPU, true, false, nil
		case KeyEsc, KeyQuit:
			return "", sum.SelectedGPU, false, true, nil
		case KeyChar:
			query, cursor = appendPrintable(query, buf[:n]), 0
		}
	}
}

// WaitDeployedAction waits on Screen 2 for Enter (chat), 'o' (configure OpenCode), or 's'/Esc (stop).
func WaitDeployedAction(in *os.File, out io.Writer, info colab.ProxyInfo, envCmd string, onOpenCode func() string) bool {
	restore, err := enableRawInput(in)
	if err != nil {
		return true
	}
	defer restore()
	defer enterAltScreen(out)()
	note, buf := "", make([]byte, 16)
	for {
		RenderDeployed(out, info, note, envCmd)
		n, rerr := in.Read(buf)
		if rerr != nil || n == 0 {
			return false
		}
		k, ch := DecodeKey(buf[:n])
		switch {
		case k == KeyEnter:
			return true
		case k == KeyChar && (ch == 'o' || ch == 'O'):
			note = onOpenCode()
		case k == KeyEsc || k == KeyQuit || (k == KeyChar && (ch == 's' || ch == 'S' || ch == 'q' || ch == 'Q')):
			return false
		}
	}
}

func enterAltScreen(out io.Writer) func() {
	_, _ = io.WriteString(out, "\x1b[?1049h\x1b[?25l")
	return func() {
		_, _ = io.WriteString(out, "\x1b[?25h\x1b[?1049l")
	}
}

func filterFits(fits []catalog.ModelFit, query string) []catalog.ModelFit {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return fits
	}
	var out []catalog.ModelFit
	for _, f := range fits {
		if strings.Contains(strings.ToLower(f.Model.ID), q) {
			out = append(out, f)
		}
	}
	return out
}

func nextGPU(eligible []string, cur string) string {
	if len(eligible) == 0 {
		return cur
	}
	for i, g := range eligible {
		if strings.EqualFold(g, cur) {
			return eligible[(i+1)%len(eligible)]
		}
	}
	return eligible[0]
}

func appendPrintable(cur string, chunk []byte) string {
	var b strings.Builder
	b.WriteString(cur)
	for _, c := range chunk {
		if c >= 0x20 && c < 0x7f {
			b.WriteByte(c)
		}
	}
	return b.String()
}
