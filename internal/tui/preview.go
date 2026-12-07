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
	cursor, buf := 0, make([]byte, 32)
	for {
		RenderModelPreview(out, sum, est, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return PreviewEditModel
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
				return PreviewDeploy
			case 1:
				return PreviewPickGPU
			default:
				return PreviewEditModel
			}
		case KeyEsc, KeyLeft:
			return PreviewEditModel
		case KeyQuit:
			return PreviewQuit
		}
	}
}

// RenderModelPreview draws a crisp hairline card with VRAM fill gauge and TPS / First Token preview.
func RenderModelPreview(w io.Writer, sum ComputeSummary, est catalog.PerfEstimate, cursor int) {
	var b bytes.Buffer
	b.WriteByte('\n')
	gpuHdr, _ := gpuHeader(sum)
	targetName := catalog.ChipDisplayName(est.TargetGPU)
	if est.AutoPicked && targetName != "" {
		gpuHdr = fmt.Sprintf("Auto -> %s (%d GB)", targetName, est.VRAMGB)
	}
	writeCardBox(&b, gpuHdr+" · Hardware fit", previewCardLines(est))
	b.WriteByte('\n')
	deployLbl := "Deploy now"
	if targetName != "" {
		deployLbl = fmt.Sprintf("Deploy on %s now", targetName)
	}
	for i, lbl := range []string{deployLbl, "Pick a different GPU", "Edit / pick a different model"} {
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
