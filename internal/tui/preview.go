// preview.go renders the pre-deploy TPS, TTFT, quant, and hardware fit preview screen.
package tui

import (
	"bytes"
	"fmt"
	"io"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

// ConfirmModelPreview shows estimated hardware performance and waits for Deploy, Edit/Back, or Quit.
func ConfirmModelPreview(in io.Reader, out io.Writer, sum ComputeSummary, est catalog.PerfEstimate) (deploy, back, quit bool) {
	cursor, buf := 0, make([]byte, 32)
	for {
		RenderModelPreview(out, sum, est, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return false, true, false
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp, KeyDown:
			cursor = 1 - cursor
		case KeyEnter:
			return cursor == 0, cursor == 1, false
		case KeyEsc, KeyLeft:
			return false, true, false
		case KeyQuit:
			return false, false, true
		}
	}
}

// RenderModelPreview draws hardware, quant size, fit grade, and approx TPS / First Token speed.
func RenderModelPreview(w io.Writer, sum ComputeSummary, est catalog.PerfEstimate, cursor int) {
	var b bytes.Buffer
	gpuHdr, _ := gpuHeader(sum)
	if est.AutoPicked && est.TargetGPU != "" {
		gpuHdr = fmt.Sprintf("Auto -> %s (%d GB VRAM)", est.TargetGPU, est.VRAMGB)
	}
	fmt.Fprintf(&b, "\n  colabllm · %s\n", gpuHdr)
	fmt.Fprint(&b, "  Step 2 of 3 — Performance preview\n\n")
	writePreviewMetrics(&b, est)
	deployLbl := "Deploy now"
	if est.TargetGPU != "" {
		deployLbl = fmt.Sprintf("Deploy on %s now", est.TargetGPU)
	}
	for i, lbl := range []string{deployLbl, "Edit / pick a different model"} {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[36m> \x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  Up/Down · Enter · Esc back\n")
	flushInteractiveFrame(w, b.String())
}

func writePreviewMetrics(b *bytes.Buffer, est catalog.PerfEstimate) {
	badge, fitText := formatFitCell(catalog.ModelFit{Model: catalog.Model{Q4Bytes: est.ModelBytes}}, est.TargetGPU)
	fmt.Fprintf(b, "  Model:       %s\n", truncName(est.ModelID, 56))
	fmt.Fprintf(b, "  Quant:       %s · %s   %s %s\n", est.Quant, FormatBytesGB(est.ModelBytes), badge, fitText)
	hwNote := ""
	if est.AutoPicked {
		hwNote = "  \x1b[2m· auto-selected for best CU fit\x1b[0m"
	}
	fmt.Fprintf(b, "  Hardware:    %s (%d GB VRAM)%s\n\n", est.TargetGPU, est.VRAMGB, hwNote)
	if est.MeasuredTPS > 0 {
		fmt.Fprintf(b, "  Speed:       %s  \x1b[2m(measured)\x1b[0m\n", FormatTPSBar(est.MeasuredTPS))
	} else if est.EstTPS > 0 {
		fmt.Fprintf(b, "  Est. Speed:  ~%s  \x1b[2m(approx)\x1b[0m\n", FormatTPSBar(est.EstTPS))
	}
	if est.EstTTFT > 0 {
		fmt.Fprintf(b, "  First Token: ~%s  \x1b[2m(approx · ~512-tok prompt)\x1b[0m\n", formatTTFT(est.EstTTFT))
	}
	b.WriteByte('\n')
}

func formatTTFT(sec float64) string {
	if sec < 1.0 {
		return fmt.Sprintf("%d ms", int(sec*1000))
	}
	return fmt.Sprintf("%.1fs", sec)
}
