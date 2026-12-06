// keys.go manages raw single-key/alt-screen sessions and decodes keys/bracketed paste.
package tui

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
)

type Key int

const (
	KeyNone Key = iota
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyTab
	KeyShiftTab
	KeyEnter
	KeyBackspace
	KeyClear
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
	case bytes.HasPrefix(b, []byte("\x1b[C")), bytes.HasPrefix(b, []byte("\x1bOC")):
		return KeyRight, nil
	case bytes.HasPrefix(b, []byte("\x1b[Z")):
		return KeyShiftTab, nil
	case len(b) == 1 && b[0] == 0x1b:
		return KeyEsc, nil
	case b[0] == '\t':
		return KeyTab, nil
	case b[0] == '\r' || b[0] == '\n':
		return KeyEnter, nil
	case b[0] == 0x7f || b[0] == 0x08:
		return KeyBackspace, nil
	case b[0] == 0x15:
		return KeyClear, nil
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

func flushInteractiveFrame(w io.Writer, body string) {
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	var frame bytes.Buffer
	frame.WriteString("\x1b[?2026h\x1b[H")
	for _, line := range lines {
		frame.WriteString(line)
		frame.WriteString("\x1b[K\n")
	}
	frame.WriteString("\x1b[J\x1b[?2026l")
	_, _ = w.Write(frame.Bytes())
}
