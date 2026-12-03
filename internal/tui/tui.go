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
	"github.com/SmitMachhi/colabllm/internal/infer"
)

type Key int

const (
	KeyNone Key = iota
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyEnter
	KeySlash
	KeyQuit
)

// DecodeKey converts raw terminal bytes (ANSI, VT, Vi, Ctrl-C) into a typed Key.
func DecodeKey(b []byte) Key {
	if len(b) == 0 {
		return KeyNone
	}
	arrows := map[string]Key{"\x1b[A": KeyUp, "\x1bOA": KeyUp, "\x1b[B": KeyDown, "\x1bOB": KeyDown, "\x1b[C": KeyRight, "\x1bOC": KeyRight, "\x1b[D": KeyLeft, "\x1bOD": KeyLeft}
	for seq, k := range arrows {
		if bytes.HasPrefix(b, []byte(seq)) {
			return k
		}
	}
	switch b[0] {
	case 'k', 'K':
		return KeyUp
	case 'j', 'J':
		return KeyDown
	case 'h', 'H':
		return KeyLeft
	case 'l', 'L':
		return KeyRight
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

// PickModel runs the 4-way arrow-key picker (Up/Down model, Left/Right GPU, Enter start).
func PickModel(in *os.File, out io.Writer, sum ComputeSummary, fits []catalog.ModelFit, bench map[string]float64) (catalog.ModelFit, string, bool, error) {
	if len(fits) == 0 {
		RenderScreen(out, sum, fits, 0, false)
		return catalog.ModelFit{}, "", true, fmt.Errorf("no models fit your eligible GPUs")
	}
	restore, err := enableRawInput(in)
	if err != nil {
		return fallbackNumericPick(in, out, sum, fits)
	}
	defer restore()

	cursor := 0
	buf := make([]byte, 16)
	for {
		RenderScreen(out, sum, fits, cursor, true)
		n, rerr := in.Read(buf)
		if rerr != nil || n == 0 {
			return catalog.ModelFit{}, "", true, nil
		}
		switch DecodeKey(buf[:n]) {
		case KeyUp:
			cursor = (cursor - 1 + len(fits)) % len(fits)
		case KeyDown:
			cursor = (cursor + 1) % len(fits)
		case KeyLeft:
			fits[cursor] = cycleGPU(fits[cursor], sum.EligibleCodes, bench, -1)
		case KeyRight:
			fits[cursor] = cycleGPU(fits[cursor], sum.EligibleCodes, bench, 1)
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

func cycleGPU(fit catalog.ModelFit, eligible []string, bench map[string]float64, delta int) catalog.ModelFit {
	opts := catalog.FittingGPUs(fit.Model.MinVRAMGB, eligible)
	if len(opts) <= 1 {
		return fit
	}
	idx := 0
	for i, g := range opts {
		if g.Code == fit.BestGPU.Code {
			idx = i
			break
		}
	}
	next := opts[(idx+delta+len(opts))%len(opts)]
	fit.BestGPU = next
	fit.EstTPS, fit.Measured = catalog.EstimateTPS(fit.Model.SizeGB, next), false
	if v, ok := bench[fit.Model.ID+"@"+next.Code]; ok && v > 0 {
		fit.EstTPS, fit.Measured = int(v), true
	}
	return fit
}

func fallbackNumericPick(in io.Reader, out io.Writer, sum ComputeSummary, fits []catalog.ModelFit) (catalog.ModelFit, string, bool, error) {
	RenderScreen(out, sum, fits, 0, false)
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
