// preview.go renders the pre-deploy TPS, TTFT, quant, and hardware fit preview screen.
package tui

import (
	"bytes"
	"fmt"
	"io"

	"github.com/SmitMachhi/colabllm/internal/catalog"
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
	if est.AutoPicked && est.TargetGPU != "" {
		gpuHdr = fmt.Sprintf("Auto -> %s (%d GB)", est.TargetGPU, est.VRAMGB)
	}
	writeCardBox(&b, gpuHdr+" · Performance preview", previewCardLines(est))
	b.WriteByte('\n')
	deployLbl := "Deploy now"
	if est.TargetGPU != "" {
		deployLbl = fmt.Sprintf("Deploy on %s now", est.TargetGPU)
	}
	for i, lbl := range []string{deployLbl, "Pick a different GPU", "Edit / pick a different model"} {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc back\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func previewCardLines(est catalog.PerfEstimate) []string {
	badge, fitText := formatFitCell(catalog.ModelFit{Model: catalog.Model{Q4Bytes: est.ModelBytes}}, est.TargetGPU)
	lines := []string{
		"Model:       " + truncName(est.ModelID, 52),
		fmt.Sprintf("Quant:       %s · %s  %s %s", est.Quant, formatBytesGB(est.ModelBytes), badge, fitText),
		"VRAM:        " + formatVRAMGauge(est.ModelBytes, est.VRAMGB),
	}
	if est.MeasuredTPS > 0 {
		lines = append(lines, "Speed:       "+formatTPSBar(est.MeasuredTPS)+"  \x1b[2m(measured)\x1b[0m")
	} else if est.EstTPS > 0 {
		lines = append(lines, "Est. Speed:  ~"+formatTPSBar(est.EstTPS))
	}
	if est.EstTTFT > 0 {
		lines = append(lines, fmt.Sprintf("First Token: ~%s  \x1b[2m(512-tok prompt)\x1b[0m", formatTTFT(est.EstTTFT)))
	}
	return lines
}

func formatTTFT(sec float64) string {
	if sec < 1.0 {
		return fmt.Sprintf("%d ms", int(sec*1000))
	}
	return fmt.Sprintf("%.1fs", sec)
}
