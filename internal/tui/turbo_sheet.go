// turbo_sheet.go renders the 3-row sheet when a Blackwell Turbo (.ninfer) model is picked on a non-G4 GPU.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

type TurboSheetAction int

const (
	TurboSwitchG4 TurboSheetAction = iota
	TurboSearchGGUF
	TurboBack
	TurboQuit
)

// TrimNinferSuffix returns the base model name from a repo ID, stripping any -NInfer suffix case-insensitively.
func TrimNinferSuffix(repo string) string {
	s := strings.TrimSpace(repo)
	if s == "" {
		return ""
	}
	base := path.Base(s)
	low := strings.ToLower(base)
	if idx := strings.LastIndex(low, "ninfer"); idx > 0 && (base[idx-1] == '-' || base[idx-1] == '_') {
		base = strings.TrimRight(base[:idx], "-_")
	}
	return strings.TrimSpace(base)
}

func turboSheetOptions(modelID string, hasG4 bool) ([]string, []TurboSheetAction) {
	base := TrimNinferSuffix(modelID)
	var opts []string
	var acts []TurboSheetAction
	if hasG4 {
		opts = append(opts, "Switch to G4 (RTX PRO 6000) for \x1b[33m⚡ Turbo\x1b[0m")
		acts = append(acts, TurboSwitchG4)
	}
	opts = append(opts, "Search GGUF build of "+truncName(base, 36))
	acts = append(acts, TurboSearchGGUF)
	opts = append(opts, "Back to models")
	acts = append(acts, TurboBack)
	return opts, acts
}

// RenderNonG4NinferSheet draws the calm <=3-row Blackwell-only action sheet.
func RenderNonG4NinferSheet(w io.Writer, modelID, currentGPU string, hasG4 bool, cursor int) {
	var b bytes.Buffer
	b.WriteByte('\n')
	gpuName := catalog.ChipDisplayName(currentGPU)
	if gpuName == "" {
		gpuName = "this GPU"
	}
	writeCardBox(&b, truncName(modelID, 52)+" · ⚡ Blackwell Turbo", []string{
		fmt.Sprintf("\x1b[33mNInfer (.ninfer) requires RTX PRO 6000 (G4).\x1b[0m Selected: %s.", gpuName),
	})
	b.WriteByte('\n')
	opts, _ := turboSheetOptions(modelID, hasG4)
	for i, lbl := range opts {
		ptr := "  "
		if i == cursor {
			ptr, lbl = "\x1b[1;36m> \x1b[0m", "\x1b[1m"+lbl+"\x1b[0m"
		} else if i == len(opts)-1 {
			lbl = "\x1b[2m" + lbl + "\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s\n", ptr, lbl)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter select · Esc back\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

// PickNonG4NinferSheet prompts the user to switch to G4, search GGUF, or go back.
func PickNonG4NinferSheet(in io.Reader, out io.Writer, modelID, currentGPU string, hasG4 bool) TurboSheetAction {
	_, acts := turboSheetOptions(modelID, hasG4)
	cursor, total, buf := 0, len(acts), make([]byte, 32)
	for {
		RenderNonG4NinferSheet(out, modelID, currentGPU, hasG4, cursor)
		n, err := in.Read(buf)
		if err != nil || n == 0 {
			return TurboBack
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor - 1 + total) % total
		case KeyDown:
			cursor = (cursor + 1) % total
		case KeyEnter:
			return acts[cursor]
		case KeyQuit:
			return TurboQuit
		case KeyEsc, KeyLeft:
			return TurboBack
		}
	}
}

var ninferDeployStages = []string{
	"Preflight Hugging Face model",
	"Provision Colab GPU",
	"Prepare NInfer Turbo runtime",
	"Download NInfer weights",
	"Start ninfer-serve & PQC API",
}

func deployStagesFor(d DeployView) []string {
	trimmed := strings.TrimSpace(d.Model)
	isNinfer := (trimmed != "" && TrimNinferSuffix(trimmed) != path.Base(trimmed)) || strings.Contains(strings.ToLower(d.File), ".ninfer")
	if isNinfer {
		return ninferDeployStages
	}
	return deployStages
}
