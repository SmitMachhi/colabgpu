// Package tui implements the calm 3-step wizard for GPU choice, model choice, and PQC API actions.
package tui

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

type Key int

const (
	KeyNone Key = iota
	KeyUp
	KeyDown
	KeyLeft
	KeyEnter
	KeyBackspace
	KeyEsc
	KeyQuit
	KeyChar
)

// BeginScreen enables raw single-key input + alternate screen once across consecutive steps.
func BeginScreen(in *os.File, out io.Writer) (func(), error) {
	restoreRaw, err := enableRawInput(in)
	if err != nil {
		return func() {}, err
	}
	_, _ = io.WriteString(out, "\x1b[?1049h\x1b[?25l\x1b[?2004h")
	var once sync.Once
	return func() {
		once.Do(func() {
			_, _ = io.WriteString(out, "\x1b[?2004l\x1b[?25h\x1b[?1049l")
			restoreRaw()
		})
	}, nil
}

// DecodeInput converts raw key bytes or bracketed paste sequences into a Key and ASCII payload.
func DecodeInput(b []byte) (Key, []byte) {
	if len(b) == 0 {
		return KeyNone, nil
	}
	if clean, pasted := stripPaste(b); pasted {
		return KeyChar, clean
	}
	switch {
	case bytes.HasPrefix(b, []byte("\x1b[A")), bytes.HasPrefix(b, []byte("\x1bOA")):
		return KeyUp, nil
	case bytes.HasPrefix(b, []byte("\x1b[B")), bytes.HasPrefix(b, []byte("\x1bOB")):
		return KeyDown, nil
	case bytes.HasPrefix(b, []byte("\x1b[D")), bytes.HasPrefix(b, []byte("\x1bOD")):
		return KeyLeft, nil
	case len(b) == 1 && b[0] == 0x1b:
		return KeyEsc, nil
	case b[0] == '\r' || b[0] == '\n':
		return KeyEnter, nil
	case b[0] == 0x7f || b[0] == 0x08:
		return KeyBackspace, nil
	case b[0] == 0x03:
		return KeyQuit, nil
	case b[0] >= 0x20 && b[0] < 0x7f:
		return KeyChar, b
	default:
		return KeyNone, nil
	}
}

func stripPaste(b []byte) ([]byte, bool) {
	s, e := []byte("\x1b[200~"), []byte("\x1b[201~")
	if !bytes.Contains(b, s) && !bytes.Contains(b, e) {
		return nil, false
	}
	c := bytes.ReplaceAll(b, s, nil)
	c = bytes.ReplaceAll(c, e, nil)
	return bytes.TrimSpace(c), true
}

// PickGPU runs Step 1 of 3: select a live eligible GPU with Up/Down + Enter.
func PickGPU(in io.Reader, out io.Writer, sum ComputeSummary, startCursor int, notice string, busy map[string]bool) (gpu string, quit bool, err error) {
	if len(sum.EligibleGPUs) == 0 {
		return "", true, nil
	}
	cursor := startCursor
	if cursor < 0 || cursor >= len(sum.EligibleGPUs) {
		cursor = 0
	}
	buf := make([]byte, 32)
	for {
		RenderStepGPU(out, sum, cursor, notice, busy)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return "", true, nil
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor - 1 + len(sum.EligibleGPUs)) % len(sum.EligibleGPUs)
		case KeyDown:
			cursor = (cursor + 1) % len(sum.EligibleGPUs)
		case KeyEnter:
			return sum.EligibleGPUs[cursor], false, nil
		case KeyEsc, KeyQuit:
			return "", true, nil
		}
	}
}

// PickModel runs Step 2 of 3: choose a model (max 5 visible), paste a HF URL, or press Left for Step 1.
func PickModel(in io.Reader, out io.Writer, sum ComputeSummary, allFits []catalog.ModelFit, notice string) (modelID string, isQuery, goBack, quit bool, err error) {
	query, cursor, buf := "", 0, make([]byte, 512)
	for {
		shown := filterFits(allFits, query)
		if cursor >= len(shown) {
			cursor = 0
		}
		RenderStepModel(out, sum, shown, query, notice, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return "", false, false, true, nil
		}
		k, chunk := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			if len(shown) > 0 {
				cursor = (cursor - 1 + len(shown)) % len(shown)
			}
		case KeyDown:
			if len(shown) > 0 {
				cursor = (cursor + 1) % len(shown)
			}
		case KeyLeft:
			if query == "" {
				return "", false, true, false, nil
			}
		case KeyBackspace:
			if len(query) > 0 {
				query, notice, cursor = query[:len(query)-1], "", 0
			}
		case KeyEnter:
			if len(shown) > 0 && (query == "" || !strings.Contains(query, "/")) {
				return shown[cursor].Model.ID, false, false, false, nil
			}
			return strings.TrimSpace(query), true, false, false, nil
		case KeyEsc, KeyQuit:
			return "", false, false, true, nil
		case KeyChar:
			query, notice, cursor = appendPrintable(query, chunk), "", 0
		}
	}
}

// WaitDeployedAction runs Step 3 of 3: Up/Down + Enter between OpenCode, Chat, and Stop.
func WaitDeployedAction(in *os.File, out io.Writer, info colab.ProxyInfo, envCmd string, onOpenCode func() string) bool {
	restore, err := BeginScreen(in, out)
	if err != nil {
		return true
	}
	defer restore()

	cursor, note, buf := 0, "", make([]byte, 16)
	for {
		RenderDeployed(out, info, cursor, note, envCmd)
		n, rerr := in.Read(buf)
		if rerr != nil || n == 0 {
			return false
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor + 2) % 3
		case KeyDown:
			cursor = (cursor + 1) % 3
		case KeyEnter:
			switch cursor {
			case 0:
				note = onOpenCode()
			case 1:
				return true
			default:
				return false
			}
		case KeyEsc, KeyQuit:
			return false
		}
	}
}
