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

// ConfirmModelPreview shows estimated hardware performance and waits for Deploy, Pick GPU, Edit, or Quit.
func ConfirmModelPreview(in io.Reader, out io.Writer, sum ComputeSummary, est catalog.PerfEstimate) PreviewAction {
	act, _ := ConfirmModelPreviewChoice(in, out, sum, est, 0)
	return act
}

// ConfirmModelPreviewChoice runs the pre-deploy Hardware fit preview with selectable context size.
func ConfirmModelPreviewChoice(in io.Reader, out io.Writer, sum ComputeSummary, est catalog.PerfEstimate, ctxLen int) (PreviewAction, int) {
	cursor, buf := 0, make([]byte, 32)
	for {
		RenderModelPreviewCtx(out, sum, est, cursor, ctxLen)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return PreviewEditModel, ctxLen
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor + 3) % 4
		case KeyDown:
			cursor = (cursor + 1) % 4
		case KeyEnter:
			switch cursor {
			case 0:
				return PreviewDeploy, ctxLen
			case 1:
				return PreviewPickGPU, ctxLen
			case 2:
				nextCtx, quit := PickContextSize(in, out, est, ctxLen)
				if quit {
					return PreviewQuit, ctxLen
				}
				ctxLen = nextCtx
			default:
				return PreviewEditModel, ctxLen
			}
		case KeyEsc, KeyLeft:
			return PreviewEditModel, ctxLen
		case KeyQuit:
			return PreviewQuit, ctxLen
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
		} else {
			lbl = "\x1b[2m" + lbl + "\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc back\x1b[0m\n")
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

func formatContextOption(ctxLen int) string {
	if ctxLen <= 0 {
		return "Change context size (Auto)"
	}
	return fmt.Sprintf("Change context size (%dK)", ctxLen/1024)
}
