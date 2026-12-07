// preview.go renders the pre-deploy quant, VRAM, and live-measured speed hardware fit screen.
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

var ctxPresets = []int{0, 8192, 32768, 65536, 131072}

// ConfirmModelPreview shows estimated hardware performance and waits for Deploy, Pick GPU, Edit, or Quit.
func ConfirmModelPreview(in io.Reader, out io.Writer, sum ComputeSummary, est catalog.PerfEstimate) PreviewAction {
	act, _ := ConfirmModelPreviewChoice(in, out, sum, est, 0)
	return act
}

// ConfirmModelPreviewChoice runs the pre-deploy Hardware fit preview with selectable context size.
func ConfirmModelPreviewChoice(in io.Reader, out io.Writer, sum ComputeSummary, est catalog.PerfEstimate, ctxLen int) (PreviewAction, int) {
	cursor, ctxIdx, buf := 0, ctxPresetIndex(ctxLen), make([]byte, 32)
	for {
		RenderModelPreviewCtx(out, sum, est, cursor, ctxPresets[ctxIdx])
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return PreviewEditModel, ctxPresets[ctxIdx]
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor + 3) % 4
		case KeyDown:
			cursor = (cursor + 1) % 4
		case KeyLeft:
			if cursor == 2 {
				ctxIdx = (ctxIdx + len(ctxPresets) - 1) % len(ctxPresets)
				continue
			}
			return PreviewEditModel, ctxPresets[ctxIdx]
		case KeyRight:
			if cursor == 2 {
				ctxIdx = (ctxIdx + 1) % len(ctxPresets)
			}
		case KeyEnter:
			switch cursor {
			case 0:
				return PreviewDeploy, ctxPresets[ctxIdx]
			case 1:
				return PreviewPickGPU, ctxPresets[ctxIdx]
			case 2:
				ctxIdx = (ctxIdx + 1) % len(ctxPresets)
			default:
				return PreviewEditModel, ctxPresets[ctxIdx]
			}
		case KeyEsc:
			return PreviewEditModel, ctxPresets[ctxIdx]
		case KeyQuit:
			return PreviewQuit, ctxPresets[ctxIdx]
		}
	}
}

// RenderModelPreview draws a crisp hairline card with default Auto context preview.
func RenderModelPreview(w io.Writer, sum ComputeSummary, est catalog.PerfEstimate, cursor int) {
	RenderModelPreviewCtx(w, sum, est, cursor, 0)
}

// RenderModelPreviewCtx draws the Hardware fit card and context window guidance/selector.
func RenderModelPreviewCtx(w io.Writer, sum ComputeSummary, est catalog.PerfEstimate, cursor, ctxLen int) {
	var b bytes.Buffer
	b.WriteByte('\n')
	gpuHdr, _ := gpuHeader(sum)
	targetName := catalog.ChipDisplayName(est.TargetGPU)
	if est.AutoPicked && targetName != "" {
		gpuHdr = fmt.Sprintf("Auto -> %s (%d GB)", targetName, est.VRAMGB)
	}
	writeCardBox(&b, gpuHdr+" · Hardware fit", previewCardLines(est, ctxLen))
	b.WriteByte('\n')
	deployLbl := "Deploy now"
	if targetName != "" {
		deployLbl = fmt.Sprintf("Deploy on %s now", targetName)
	}
	for i, lbl := range []string{deployLbl, "Pick a different GPU", formatContextOption(ctxLen), "Edit / pick a different model"} {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[1;36m> \x1b[0m"
			lbl = "\x1b[1m" + lbl + "\x1b[0m"
		} else if i != 2 {
			lbl = "\x1b[2m" + lbl + "\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter/←/→ context · Esc back\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func previewCardLines(est catalog.PerfEstimate, ctxLen int) []string {
	badge, fitText := formatFitCell(catalog.ModelFit{Model: catalog.Model{Q4Bytes: est.ModelBytes}}, est.TargetGPU)
	lines := []string{
		"\x1b[2mModel:\x1b[0m       \x1b[1m" + truncName(est.ModelID, 52) + "\x1b[0m",
		fmt.Sprintf("\x1b[2mQuant:\x1b[0m       \x1b[36m%s · %s\x1b[0m  %s %s", est.Quant, formatBytesGB(est.ModelBytes), badge, fitText),
		"\x1b[2mVRAM:\x1b[0m        " + formatVRAMGauge(est.ModelBytes, est.VRAMGB),
		"\x1b[2mContext:\x1b[0m     " + formatContextCardLine(est, ctxLen),
	}
	if est.MeasuredTPS > 0 {
		lines = append(lines, "\x1b[2mSpeed:\x1b[0m       "+formatTPSBar(est.MeasuredTPS)+"  \x1b[2m(measured)\x1b[0m")
	}
	return lines
}

func formatContextCardLine(est catalog.PerfEstimate, ctxLen int) string {
	if ctxLen <= 0 {
		return "\x1b[32mAuto (highly recommended)\x1b[0m \x1b[2m· picks largest safe window for VRAM\x1b[0m"
	}
	gpuName := catalog.ChipDisplayName(est.TargetGPU)
	if gpuName == "" {
		gpuName = "this GPU"
	}
	freeKV := float64(est.VRAMGB) - float64(est.ModelBytes)/1e9
	risky := est.VRAMGB > 0 && ((ctxLen >= 131072 && freeKV < 18) || (ctxLen >= 65536 && freeKV < 8) || (ctxLen >= 32768 && freeKV < 4))
	if risky {
		return fmt.Sprintf("\x1b[33m%d tokens · may be too big for %s (won't load if OOM)\x1b[0m", ctxLen, gpuName)
	}
	return fmt.Sprintf("\x1b[36m%d tokens\x1b[0m \x1b[2m· fixed cap (too big won't load)\x1b[0m", ctxLen)
}

func formatContextOption(ctxLen int) string {
	if ctxLen <= 0 {
		return "Context: Auto (Recommended)  ◀ ▶"
	}
	return fmt.Sprintf("Context: %dK (%d)  ◀ ▶", ctxLen/1024, ctxLen)
}

func ctxPresetIndex(ctxLen int) int {
	for i, p := range ctxPresets {
		if p == ctxLen {
			return i
		}
	}
	return 0
}
