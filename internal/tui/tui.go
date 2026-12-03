// Package tui renders the human single-screen subscription overview, arrow-key picker, and chat prompt.
package tui

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/infer"
)

type Key int

const (
	KeyNone Key = iota
	KeyUp
	KeyDown
	KeyEnter
	KeySlash
	KeyQuit
)

// DecodeKey converts raw terminal bytes (ANSI, VT, Vi, Ctrl-C) into a typed Key.
func DecodeKey(b []byte) Key {
	if len(b) == 0 {
		return KeyNone
	}
	if bytes.HasPrefix(b, []byte{0x1b, '[', 'A'}) || bytes.HasPrefix(b, []byte{0x1b, 'O', 'A'}) {
		return KeyUp
	}
	if bytes.HasPrefix(b, []byte{0x1b, '[', 'B'}) || bytes.HasPrefix(b, []byte{0x1b, 'O', 'B'}) {
		return KeyDown
	}
	switch b[0] {
	case 'k', 'K':
		return KeyUp
	case 'j', 'J':
		return KeyDown
	case '\r', '\n':
		return KeyEnter
	case '/':
		return KeySlash
	case 'q', 'Q', 0x03:
		return KeyQuit
	default:
		return KeyNone
	}
}

// RenderScreen draws the subscription GPU overview and models in interactive or static `ls` mode.
func RenderScreen(w io.Writer, planName, badge string, gpus []string, warm *colab.ProxyInfo, fits []catalog.ModelFit, cursor int, interactive bool) {
	if interactive {
		fmt.Fprint(w, "\x1b[2J\x1b[H")
	}
	fmt.Fprintf(w, "\n  COLABLLM · %s   %s\n", planName, badge)
	fmt.Fprintf(w, "  GPUs: %s\n", strings.Join(gpus, ", "))
	if warm != nil {
		fmt.Fprintf(w, "  WARM: %s on %s (%s)\n", warm.Model, warm.GPU, warm.LocalURL)
	}
	fmt.Fprintln(w, "  ─────────────────────────────────────────────────────────────────────")
	if len(fits) == 0 {
		fmt.Fprintln(w, "  No catalog models fit these GPUs.")
		return
	}
	fmt.Fprintln(w, "    MODEL                  GPU   CTX   SPEED      NOTE")
	for i, f := range fits {
		mark, tag := "  ", "~"
		if interactive && i == cursor {
			mark = "\x1b[36;1m▸ \x1b[0m"
		}
		if f.Measured {
			tag = " "
		}
		fmt.Fprintf(w, "  %s%-21s  %-4s  %2dK   %s%3d tok/s  %s\n",
			mark, trimLabel(f.Model.Name, 21), f.BestGPU.Code, f.Model.ContextK, tag, f.EstTPS, f.Model.Note)
	}
	fmt.Fprintln(w, "  ─────────────────────────────────────────────────────────────────────")
	if interactive {
		fmt.Fprint(w, "  [Up/Down: move · Enter: start · /: Hugging Face search · q: quit] ")
		return
	}
	fmt.Fprintln(w, "  Run \"colabllm\" (with no arguments) to navigate with arrow keys.")
}

func trimLabel(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// PickModel lets the user move with arrow keys to select a model, request HF search, or quit.
func PickModel(in *os.File, out io.Writer, planName, badge string, gpus []string, warm *colab.ProxyInfo, fits []catalog.ModelFit) (catalog.ModelFit, string, bool, error) {
	if len(fits) == 0 {
		RenderScreen(out, planName, badge, gpus, warm, fits, 0, false)
		return catalog.ModelFit{}, "", true, nil
	}
	restore, err := enableRawInput(in)
	if err != nil {
		return fallbackNumericPick(in, out, planName, badge, gpus, warm, fits)
	}
	defer restore()

	cursor := 0
	buf := make([]byte, 8)
	for {
		RenderScreen(out, planName, badge, gpus, warm, fits, cursor, true)
		n, rerr := in.Read(buf)
		if rerr != nil || n == 0 {
			return catalog.ModelFit{}, "", true, nil
		}
		switch DecodeKey(buf[:n]) {
		case KeyUp:
			cursor = (cursor - 1 + len(fits)) % len(fits)
		case KeyDown:
			cursor = (cursor + 1) % len(fits)
		case KeyEnter:
			fmt.Fprintln(out)
			return fits[cursor], "", false, nil
		case KeySlash:
			restore()
			q := readLinePrompt(in, out, "\n  Search Hugging Face GGUF: ")
			return catalog.ModelFit{}, q, false, nil
		case KeyQuit:
			fmt.Fprintln(out)
			return catalog.ModelFit{}, "", true, nil
		}
	}
}

func fallbackNumericPick(in io.Reader, out io.Writer, planName, badge string, gpus []string, warm *colab.ProxyInfo, fits []catalog.ModelFit) (catalog.ModelFit, string, bool, error) {
	RenderScreen(out, planName, badge, gpus, warm, fits, 0, false)
	s := readLinePrompt(in, out, "\n  Enter to start #1, q to quit: ")
	if s == "q" || s == "quit" {
		return catalog.ModelFit{}, "", true, nil
	}
	return fits[0], "", false, nil
}

func readLinePrompt(in io.Reader, out io.Writer, prompt string) string {
	fmt.Fprint(out, prompt)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	return strings.TrimSpace(line)
}

// ChatLoop reads interactive user turns and streams responses until /quit or EOF.
func ChatLoop(ctx context.Context, client *http.Client, baseURL, model string, in io.Reader, out io.Writer) error {
	fmt.Fprintf(out, "\n  READY on %s (model: %s)\n  Type a prompt or /quit:\n\n", baseURL, model)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for {
		fmt.Fprint(out, "  > ")
		if !sc.Scan() {
			return nil
		}
		q := strings.TrimSpace(sc.Text())
		if q == "" {
			continue
		}
		if q == "/quit" || q == "quit" || q == "exit" {
			return nil
		}
		fmt.Fprintln(out)
		if _, _, err := infer.ChatStream(ctx, client, baseURL, model, q, out); err != nil {
			fmt.Fprintf(out, "\n  error: %v\n", err)
		}
		fmt.Fprintln(out)
	}
}
