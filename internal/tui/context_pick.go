// context_pick.go renders the 5-option vertical context window selector with live VRAM fit grading.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"math"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

var ctxPresets = []int{0, 8192, 32768, 65536, 131072}

// PickContextSize lets the user choose Auto or a fixed context cap from a 5-item list.
func PickContextSize(in io.Reader, out io.Writer, est catalog.PerfEstimate, current int) (chosen int, quit bool) {
	cursor, buf := ctxPresetIndex(current), make([]byte, 32)
	for {
		RenderContextPicker(out, est, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return current, false
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor + len(ctxPresets) - 1) % len(ctxPresets)
		case KeyDown:
			cursor = (cursor + 1) % len(ctxPresets)
		case KeyEnter:
			return ctxPresets[cursor], false
		case KeyEsc, KeyLeft:
			return current, false
		case KeyQuit:
			return current, true
		}
	}
}

// RenderContextPicker draws the 5 context presets with green/yellow/red VRAM headroom indicators.
func RenderContextPicker(w io.Writer, est catalog.PerfEstimate, cursor int) {
	var b bytes.Buffer
	gpuName := catalog.ChipDisplayName(est.TargetGPU)
	if gpuName == "" {
		gpuName = "Auto"
	}
	if est.VRAMGB > 0 {
		freeKV := math.Max(0, float64(est.VRAMGB)-float64(est.ModelBytes)/1e9)
		fmt.Fprintf(&b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m·\x1b[0m \x1b[36m%s (%d GB · %.1f GB KV free)\x1b[0m\n", gpuName, est.VRAMGB, freeKV)
	} else {
		fmt.Fprintf(&b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m·\x1b[0m \x1b[36m%s\x1b[0m\n", gpuName)
	}
	fmt.Fprint(&b, "  \x1b[2mPick context size — too large won't load (OOM)\x1b[0m\n\n")
	for i, ctxLen := range ctxPresets {
		ptr, selected := "  ", i == cursor
		if selected {
			ptr = "\x1b[1;36m> \x1b[0m"
		}
		badge, note, clr := contextFitStatus(est, ctxLen)
		lbl := formatContextPresetLabel(ctxLen)
		if selected {
			lbl = "\x1b[1m" + lbl + "\x1b[0m"
		}
		fmt.Fprintf(&b, "  %s%s %-26s %s%s\x1b[0m\n", ptr, badge, lbl, clr, note)
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter select · Esc back\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func formatContextPresetLabel(ctxLen int) string {
	switch ctxLen {
	case 0:
		return "Auto (highly recommended)"
	case 8192:
		return "8K   (8192)"
	default:
		return fmt.Sprintf("%-4s (%d)", fmt.Sprintf("%dK", ctxLen/1024), ctxLen)
	}
}

func formatContextCardLine(est catalog.PerfEstimate, ctxLen int) string {
	if ctxLen <= 0 {
		return "\x1b[32mAuto (highly recommended)\x1b[0m \x1b[2m· fits largest safe window in VRAM\x1b[0m"
	}
	badge, note, clr := contextFitStatus(est, ctxLen)
	return fmt.Sprintf("%s %s%d tokens · %s\x1b[0m", badge, clr, ctxLen, note)
}

func contextFitStatus(est catalog.PerfEstimate, ctxLen int) (badge, note, color string) {
	if ctxLen <= 0 {
		return "\x1b[32m●\x1b[0m", "fits largest safe window in VRAM", "\x1b[2m"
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
	r, ok := rules[ctxLen]
	if !ok {
		r.tag, r.goodMin, r.warnMin = "custom", float64(ctxLen)/4096, float64(ctxLen)/8192
	}
	if est.VRAMGB <= 0 {
		return "\x1b[36m●\x1b[0m", r.tag + " · fixed cap", "\x1b[2m"
	}
	gpu := catalog.ChipDisplayName(est.TargetGPU)
	if gpu == "" {
		gpu = "GPU"
	}
	freeKV := float64(est.VRAMGB) - float64(est.ModelBytes)/1e9
	if freeKV >= r.goodMin {
		return "\x1b[32m●\x1b[0m", r.tag + " · fits VRAM", "\x1b[2m"
	}
	if freeKV >= r.warnMin {
		msg := "may not load"
		if ctxLen <= 8192 {
			msg = "may offload"
		}
		return "\x1b[33m◐\x1b[0m", fmt.Sprintf("tight for %s · %s", gpu, msg), "\x1b[33m"
	}
	return "\x1b[31m○\x1b[0m", fmt.Sprintf("too big for %s · won't load", gpu), "\x1b[31m"
}

func ctxPresetIndex(ctxLen int) int {
	for i, p := range ctxPresets {
		if p == ctxLen {
			return i
		}
	}
	return 0
}
