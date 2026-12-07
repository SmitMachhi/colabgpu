// manual.go renders and handles the dedicated Paste GGUF screen with live repo/quant parsing.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/hf"
)

const step2Footer = "\n  \x1b[2mUp/Down · Tab/→ category · Enter select · Left back · Esc quit\x1b[0m\n"

// RenderStepModel draws Step 2 of 3: [Enter Manually] + up to 4 live models (max 5 visible rows).
func RenderStepModel(w io.Writer, sum ComputeSummary, fits []catalog.ModelFit, searchLabel, notice string, cursor int) {
	var b bytes.Buffer
	_, gradeGPU := writeStep2Chrome(&b, sum, searchLabel, notice, cursor-1, len(fits))
	start, end := step2Window(1+len(fits), cursor, 5)
	for idx := start; idx < end; idx++ {
		ptr := "  "
		if idx == cursor {
			ptr = "\x1b[1;36m> \x1b[0m"
		}
		if idx == 0 {
			if idx == cursor {
				fmt.Fprintf(&b, "  %s\x1b[36m+\x1b[0m \x1b[1mEnter manually\x1b[0m  \x1b[2mPaste HF link, org/repo, or search\x1b[0m\n", ptr)
			} else {
				fmt.Fprintf(&b, "  %s\x1b[2m+ Enter manually  Paste HF link, org/repo, or search\x1b[0m\n", ptr)
			}
			continue
		}
		formatModelRow(&b, ptr, gradeGPU, fits[idx-1], idx == cursor)
	}
	rows := end - start
	if len(fits) == 0 && searchLabel != "" {
		fmt.Fprintf(&b, "  No GGUF models matched %q.\n", searchLabel)
		rows++
	}
	for ; rows < 5; rows++ {
		b.WriteByte('\n')
	}
	b.WriteString(step2Footer)
	flushInteractiveFrame(w, b.String())
}

// RenderStepModelLoading keeps Step 2's layout locked with an animated shimmer while a category loads.
func RenderStepModelLoading(w io.Writer, sum ComputeSummary, tick int) {
	var b bytes.Buffer
	writeStep2Chrome(&b, sum, "", "", -1, -1)
	fmt.Fprint(&b, "  \x1b[1;36m> \x1b[0m\x1b[36m+\x1b[0m \x1b[1mEnter manually\x1b[0m  \x1b[2mPaste HF link, org/repo, or search\x1b[0m\n")
	for row := 0; row < 4; row++ {
		b.WriteString(formatSkeletonRow(row, tick))
	}
	b.WriteString(step2Footer)
	flushInteractiveFrame(w, b.String())
}

func writeStep2Chrome(b *bytes.Buffer, sum ComputeSummary, searchLabel, notice string, modelCursor, total int) (string, string) {
	gpuHdr, gradeGPU := gpuHeader(sum)
	fmt.Fprintf(b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m·\x1b[0m \x1b[36m%s\x1b[0m\n", gpuHdr)
	fmt.Fprint(b, "  \x1b[2mStep 2 of 3 — Pick a model\x1b[0m\n\n")
	if notice != "" {
		fmt.Fprintf(b, "  \x1b[33m%s\x1b[0m\n", truncName(notice, 74))
	}
	if searchLabel != "" {
		fmt.Fprintf(b, "  \x1b[36mSearch:\x1b[0m %q  \x1b[2m(%d found · Tab for categories)\x1b[0m\n", searchLabel, total)
	} else if len(sum.Categories) > 0 {
		fmt.Fprintf(b, "  %s\n", formatCategoryTabs(sum.Categories, sum.ActiveCategory, modelCursor, total))
	}
	b.WriteString("  \x1b[2m────────────────────────────────────────────────────────────────\x1b[0m\n")
	return gpuHdr, gradeGPU
}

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
	fmt.Fprintf(&b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m·\x1b[0m \x1b[36m%s\x1b[0m\n", gpuHdr)
	fmt.Fprint(&b, "  \x1b[2mStep 2 of 3 — Paste GGUF model\x1b[0m\n\n")
	fmt.Fprint(&b, "  Paste a Hugging Face GGUF URL, org/repo, or search keyword:\n\n")
	fmt.Fprintf(&b, "  \x1b[36m>\x1b[0m %s_\n\n", input)
	if notice != "" {
		fmt.Fprintf(&b, "  \x1b[33m%s\x1b[0m\n\n", truncName(notice, 74))
	}
	writeManualPreview(&b, input)
	fmt.Fprint(&b, "\n  \x1b[2mEnter verify & continue · Ctrl+U clear · Esc back to models\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func writeManualPreview(w io.Writer, input string) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		fmt.Fprint(w, "  \x1b[2mAccepted formats:\n")
		fmt.Fprint(w, "    · https://huggingface.co/unsloth/Qwen3.8-27B-GGUF\n")
		fmt.Fprint(w, "    · unsloth/Qwen3.8-27B-GGUF\n")
		fmt.Fprint(w, "    · unsloth/Qwen3.8-27B-GGUF:Q4_K_M   (pin exact quant)\n")
		fmt.Fprint(w, "    · deepseek                           (search Hugging Face)\x1b[0m\n")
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
