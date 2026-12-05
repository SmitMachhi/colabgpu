// Package tui implements the calm 3-step wizard for GPU choice, model choice, and PQC API actions.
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
	KeyLeft
	KeyEnter
	KeyBackspace
	KeyEsc
	KeyQuit
	KeyChar
)

// DecodeKey converts raw terminal bytes into a typed Key and optional printable ASCII byte.
func DecodeKey(b []byte) (Key, byte) {
	if len(b) == 0 {
		return KeyNone, 0
	}
	switch {
	case bytes.HasPrefix(b, []byte("\x1b[A")), bytes.HasPrefix(b, []byte("\x1bOA")):
		return KeyUp, 0
	case bytes.HasPrefix(b, []byte("\x1b[B")), bytes.HasPrefix(b, []byte("\x1bOB")):
		return KeyDown, 0
	case bytes.HasPrefix(b, []byte("\x1b[D")), bytes.HasPrefix(b, []byte("\x1bOD")):
		return KeyLeft, 0
	case len(b) == 1 && b[0] == 0x1b:
		return KeyEsc, 0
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

// PickGPU runs Step 1 of 3: select a live eligible GPU with Up/Down + Enter.
func PickGPU(in *os.File, out io.Writer, sum ComputeSummary) (gpu string, quit bool, err error) {
	if len(sum.EligibleGPUs) == 0 {
		return "", true, nil
	}
	restore, rerr := enableRawInput(in)
	if rerr != nil {
		return "", true, rerr
	}
	defer restore()
	defer enterAltScreen(out)()

	cursor, buf := 0, make([]byte, 32)
	for {
		RenderStepGPU(out, sum, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return "", true, nil
		}
		k, _ := DecodeKey(buf[:n])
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
func PickModel(in *os.File, out io.Writer, sum ComputeSummary, allFits []catalog.ModelFit) (modelID string, isQuery, goBack, quit bool, err error) {
	restore, rerr := enableRawInput(in)
	if rerr != nil {
		return "", false, false, true, rerr
	}
	defer restore()
	defer enterAltScreen(out)()

	query, cursor, buf := "", 0, make([]byte, 256)
	for {
		shown := filterFits(allFits, query)
		if cursor >= len(shown) {
			cursor = 0
		}
		RenderStepModel(out, sum, shown, query, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return "", false, false, true, nil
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
		case KeyLeft:
			if query == "" {
				return "", false, true, false, nil
			}
		case KeyBackspace:
			if len(query) > 0 {
				query, cursor = query[:len(query)-1], 0
			}
		case KeyEnter:
			if len(shown) > 0 && (query == "" || !strings.Contains(query, "/")) {
				return shown[cursor].Model.ID, false, false, false, nil
			}
			return strings.TrimSpace(query), true, false, false, nil
		case KeyEsc, KeyQuit:
			return "", false, false, true, nil
		case KeyChar:
			query, cursor = appendPrintable(query, buf[:n]), 0
		}
	}
}

// WaitDeployedAction runs Step 3 of 3: Up/Down + Enter between OpenCode, Chat, and Stop.
func WaitDeployedAction(in *os.File, out io.Writer, info colab.ProxyInfo, envCmd string, onOpenCode func() string) bool {
	restore, err := enableRawInput(in)
	if err != nil {
		return true
	}
	defer restore()
	defer enterAltScreen(out)()

	cursor, note, buf := 0, "", make([]byte, 16)
	for {
		RenderDeployed(out, info, cursor, note, envCmd)
		n, rerr := in.Read(buf)
		if rerr != nil || n == 0 {
			return false
		}
		k, _ := DecodeKey(buf[:n])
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

func enterAltScreen(out io.Writer) func() {
	_, _ = io.WriteString(out, "\x1b[?1049h\x1b[?25l")
	return func() {
		_, _ = io.WriteString(out, "\x1b[?25h\x1b[?1049l")
	}
}
