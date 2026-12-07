// busy.go renders the 3-option prompt when a chosen GPU is busy on Google Colab.
package tui

import (
	"bytes"
	"fmt"
	"io"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

type BusyAction int

const (
	BusyKeepTrying BusyAction = iota
	BusySwitchAuto
	BusyPickOther
	BusyQuit
)

// PromptGPUBusy asks whether to keep retrying the selected GPU, switch to Auto, or pick another GPU.
func PromptGPUBusy(in io.Reader, out io.Writer, gpuCode, modelID string) BusyAction {
	cursor, buf := 0, make([]byte, 32)
	for {
		RenderGPUBusy(out, gpuCode, modelID, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return BusyPickOther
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
				return BusyKeepTrying
			case 1:
				return BusySwitchAuto
			default:
				return BusyPickOther
			}
		case KeyEsc, KeyLeft:
			return BusyPickOther
		case KeyQuit:
			return BusyQuit
		}
	}
}

// RenderGPUBusy draws the calm 3-option prompt when a chosen GPU is busy on Colab.
func RenderGPUBusy(w io.Writer, gpuCode, modelID string, cursor int) {
	var b bytes.Buffer
	gpuName := catalog.ChipDisplayName(gpuCode)
	if gpuName == "" {
		gpuName = "GPU"
	}
	fmt.Fprintf(&b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m·\x1b[0m \x1b[33m%s is busy on Colab\x1b[0m\n", gpuName)
	fmt.Fprintf(&b, "  \x1b[2m%s\x1b[0m\n\n", truncName(modelID, 64))
	opts := []string{
		fmt.Sprintf("Keep trying %s until available", gpuName),
		"Switch to Auto (any fitting GPU)",
		"Pick a different GPU",
	}
	for i, lbl := range opts {
		ptr := "  "
		if i == cursor {
			ptr = "\x1b[1;36m> \x1b[0m"
			lbl = "\x1b[1m" + lbl + "\x1b[0m"
		} else if i >= 1 {
			lbl = "\x1b[2m" + lbl + "\x1b[0m"
		}
		if i == 0 {
			lbl += "  \x1b[2m(auto-retries with countdown)\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc back\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}
