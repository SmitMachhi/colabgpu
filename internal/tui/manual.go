// manual.go renders and handles the dedicated Paste GGUF screen with live repo/quant parsing.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/hf"
)

// PromptManualGGUF runs the Paste GGUF model prompt screen until Enter, Esc, or Ctrl+C.
func PromptManualGGUF(in io.Reader, out io.Writer, sum ComputeSummary, initial, notice string) (input string, back, quit bool) {
	val, buf := initial, make([]byte, 512)
	for {
		RenderManualGGUF(out, sum, val, notice)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return "", true, false
		}
		k, chunk := DecodeInput(buf[:n])
		switch k {
		case KeyChar:
			val, notice = appendPrintable(val, chunk), ""
		case KeyBackspace:
			if len(val) > 0 {
				val, notice = val[:len(val)-1], ""
			}
		case KeyClear:
			val, notice = "", ""
		case KeyEnter:
			if s := strings.TrimSpace(val); s != "" {
				return s, false, false
			}
			notice = "Paste a Hugging Face URL, org/repo, or keyword first"
		case KeyEsc:
			return "", true, false
		case KeyQuit:
			return "", false, true
		}
	}
}

// RenderManualGGUF draws the dedicated Paste GGUF screen with live format validation.
func RenderManualGGUF(w io.Writer, sum ComputeSummary, input, notice string) {
	var b bytes.Buffer
	gpuHdr, _ := gpuHeader(sum)
	fmt.Fprintf(&b, "\n  colabllm · %s\n", gpuHdr)
	fmt.Fprint(&b, "  Step 2 of 3 — Paste GGUF model\n\n")
	fmt.Fprint(&b, "  Paste a Hugging Face GGUF URL, org/repo, or search keyword:\n\n")
	fmt.Fprintf(&b, "  \x1b[36m>\x1b[0m %s_\n\n", input)
	if notice != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", truncName(notice, 74))
	}
	writeManualPreview(&b, input)
	fmt.Fprint(&b, "\n  Enter verify & continue · Ctrl+U clear · Esc back to models\n")
	flushInteractiveFrame(w, b.String())
}

func writeManualPreview(w io.Writer, input string) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		fmt.Fprint(w, "  Accepted formats:\n")
		fmt.Fprint(w, "    · https://huggingface.co/unsloth/Qwen3.8-27B-GGUF\n")
		fmt.Fprint(w, "    · unsloth/Qwen3.8-27B-GGUF\n")
		fmt.Fprint(w, "    · unsloth/Qwen3.8-27B-GGUF:Q4_K_M   (pin exact quant)\n")
		fmt.Fprint(w, "    · deepseek                           (search Hugging Face)\n")
		return
	}
	norm := hf.NormalizeRepoInput(trimmed)
	if strings.Contains(norm, "/") {
		repo, quant := hf.SplitRepoQuant(norm)
		fmt.Fprintf(w, "  \x1b[32m✓\x1b[0m Repo:  %s\n", repo)
		if quant != "" {
			fmt.Fprintf(w, "  \x1b[32m✓\x1b[0m Quant: %s\n", quant)
		}
		return
	}
	fmt.Fprintf(w, "  \x1b[36m→\x1b[0m Will search Hugging Face GGUFs for %q\n", trimmed)
}
