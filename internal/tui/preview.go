// preview.go renders the pre-deploy Hardware fit card and 5-row context + GPU action list.
package tui

import (
	"bytes"
	"fmt"
	"io"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

type PreviewAction int

const (
	PreviewDeploy PreviewAction = iota
	PreviewPickGPU
	PreviewEditModel
	PreviewQuit
)

var ctxOptions = []int{8192, 32768, 65536, 131072}

// RecommendedContext picks the largest safe context window (tokens) for the GPU's free KV VRAM.
func RecommendedContext(est catalog.PerfEstimate) int {
	if est.VRAMGB <= 0 {
		return 32768
	}
	freeKV := float64(est.VRAMGB) - float64(est.ModelBytes)/1e9
	switch {
	case freeKV >= 24:
		return 131072
	case freeKV >= 12:
		return 65536
	case freeKV >= 6:
		return 32768
	default:
		return 8192
	}
}

// ConfirmModelPreview shows estimated hardware performance and waits for Deploy, Pick GPU, Edit, or Quit.
func ConfirmModelPreview(in io.Reader, out io.Writer, sum ComputeSummary, est catalog.PerfEstimate) PreviewAction {
	act, _ := ConfirmModelPreviewChoice(in, out, sum, est, 0)
	return act
}

// ConfirmModelPreviewChoice puts concrete context presets directly on the preview screen, pre-selecting the recommended size.
func ConfirmModelPreviewChoice(in io.Reader, out io.Writer, sum ComputeSummary, est catalog.PerfEstimate, ctxLen int) (PreviewAction, int) {
	rec := RecommendedContext(est)
	cursor, buf := ctxOptionIndex(ctxLen, rec), make([]byte, 32)
	for {
		RenderModelPreview(out, sum, est, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return PreviewEditModel, 0
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor + 4) % 5
		case KeyDown:
			cursor = (cursor + 1) % 5
		case KeyEnter:
			if cursor < len(ctxOptions) {
				return PreviewDeploy, ctxOptions[cursor]
			}
			return PreviewPickGPU, 0
		case KeyEsc, KeyLeft:
			return PreviewEditModel, 0
		case KeyQuit:
			return PreviewQuit, 0
		}
	}
}

// RenderModelPreview draws the Hardware fit card and the 5-row concrete context / GPU list.
func RenderModelPreview(w io.Writer, sum ComputeSummary, est catalog.PerfEstimate, cursor int) {
	var b bytes.Buffer
	b.WriteByte('\n')
	gpuHdr, _ := gpuHeader(sum)
	targetName := catalog.ChipDisplayName(est.TargetGPU)
	if est.AutoPicked && targetName != "" {
		gpuHdr = fmt.Sprintf("Auto -> %s (%d GB)", targetName, est.VRAMGB)
	}
	writeCardBox(&b, gpuHdr+" · Hardware fit", previewCardLines(est))
	if targetName != "" {
		fmt.Fprintf(&b, "\n  \x1b[1mDeploy on %s now\x1b[0m \x1b[2m· pick context size:\x1b[0m\n\n", targetName)
	} else {
		fmt.Fprint(&b, "\n  \x1b[1mDeploy now\x1b[0m \x1b[2m· pick context size:\x1b[0m\n\n")
	}
	rec := RecommendedContext(est)
	for i, tokens := range ctxOptions {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[1;36m> \x1b[0m"
		}
		badge, note, clr := contextFitRow(est, tokens, rec)
		lbl := fmt.Sprintf("%-4s (%d)", fmt.Sprintf("%dK", tokens/1024), tokens)
		if i == cursor {
			lbl = "\x1b[1m" + lbl + "\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s %-13s  %s%s\x1b[0m\n", ptr, badge, lbl, clr, note)
	}
	ptr, gpuLbl := "  ", "\x1b[2mPick a different GPU\x1b[0m"
	if cursor == 4 {
		ptr, gpuLbl = "\x1b[1;36m> \x1b[0m", "\x1b[1mPick a different GPU\x1b[0m"
	}
	fmt.Fprintf(&b, "  %s%s\n", ptr, gpuLbl)
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter deploy · Esc back\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func previewCardLines(est catalog.PerfEstimate) []string {
	badge, fitText := formatFitCell(catalog.ModelFit{Model: catalog.Model{Q4Bytes: est.ModelBytes}}, est.TargetGPU)
	lines := []string{
		"\x1b[2mModel:\x1b[0m       \x1b[1m" + truncName(est.ModelID, 52) + "\x1b[0m",
		fmt.Sprintf("\x1b[2mQuant:\x1b[0m       \x1b[36m%s · %s\x1b[0m  %s %s", est.Quant, formatBytesGB(est.ModelBytes), badge, fitText),
		"\x1b[2mVRAM:\x1b[0m        " + formatVRAMGauge(est.ModelBytes, est.VRAMGB),
	}
	if est.MeasuredTPS > 0 {
		lines = append(lines, "\x1b[2mSpeed:\x1b[0m       "+formatTPSBar(est.MeasuredTPS)+"  \x1b[2m(measured)\x1b[0m")
	}
	return lines
}

func contextFitRow(est catalog.PerfEstimate, tokens, rec int) (badge, note, color string) {
	freeKV := float64(est.VRAMGB) - float64(est.ModelBytes)/1e9
	if tokens == rec {
		if est.VRAMGB > 0 && freeKV < 2 {
			return "\x1b[33m◐\x1b[0m", "recommended · tight offload", "\x1b[33m"
		}
		return "\x1b[32m●\x1b[0m", "recommended · fits VRAM", "\x1b[32m"
	}
	rules := map[int]struct {
		tag     string
		goodMin float64
		warnMin float64
	}{
		8192:   {"light", 2, 0},
		32768:  {"balanced", 6, 3},
		65536:  {"long", 12, 6},
		131072: {"max", 24, 12},
	}
	r := rules[tokens]
	if est.VRAMGB <= 0 {
		return "\x1b[36m●\x1b[0m", r.tag, "\x1b[2m"
	}
	gpu := catalog.ChipDisplayName(est.TargetGPU)
	if gpu == "" {
		gpu = "GPU"
	}
	if freeKV >= r.goodMin {
		return "\x1b[32m●\x1b[0m", r.tag + " · fits VRAM", "\x1b[2m"
	}
	if freeKV >= r.warnMin {
		msg := "may not load"
		if tokens <= 8192 {
			msg = "may offload"
		}
		return "\x1b[33m◐\x1b[0m", fmt.Sprintf("tight for %s · %s", gpu, msg), "\x1b[33m"
	}
	return "\x1b[31m○\x1b[0m", fmt.Sprintf("too big for %s · won't load", gpu), "\x1b[31m"
}

func ctxOptionIndex(ctxLen, rec int) int {
	target := ctxLen
	if target <= 0 {
		target = rec
	}
	for i, v := range ctxOptions {
		if v == target {
			return i
		}
	}
	return 1
}
