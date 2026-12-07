// anim.go provides cosine-eased comet rails, animated waveforms, shimmering bars, and optimistic skeletons.
package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

var (
	brailleSpin = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	waveGlyphs  = []string{"▁", "▂", "▃", "▄", "▅", "▆", "▇"}
	flavorNotes = [][]string{
		{"Inspecting Hugging Face shards...", "Checking parameter & quant sizes...", "Reading model config metadata..."},
		{"Waking Google Colab GPU...", "Dialing accelerator runtime...", "Negotiating PQC tunnel keys..."},
		{"Preparing CUDA 12.8 runtime...", "Linking cuBLAS & FlashAttention...", "Warming runtime environment..."},
		{"Opening 12 parallel streams...", "Streaming GGUF tensors...", "Pulling weights at line rate..."},
		{"Mapping layers to GPU VRAM...", "Allocating KV cache buffers...", "Sealing TLS 1.3 PQC gateway..."},
	}
)

func cometRail(tick, width int) string {
	const seg = 5
	if width < seg+2 {
		width = 16
	}
	span := width - seg
	phase := float64(tick%32) * (math.Pi / 16.0)
	frac := 0.5 - 0.5*math.Cos(phase)
	pos := int(math.Round(frac * float64(span)))
	if pos > span {
		pos = span
	}
	comet := "\x1b[36m━━━━\x1b[1;97m●\x1b[0m"
	if tick%32 >= 16 {
		comet = "\x1b[1;97m●\x1b[0m\x1b[36m━━━━\x1b[0m"
	}
	return "\x1b[2m" + strings.Repeat("─", pos) + "\x1b[0m" + comet + "\x1b[2m" + strings.Repeat("─", span-pos) + "\x1b[0m"
}

func waveMeter(tick int) string {
	var b strings.Builder
	for i := 0; i < 5; i++ {
		v := 0.5 + 0.5*math.Sin(float64(tick)*0.45+float64(i)*0.9)
		idx := int(math.Round(v * float64(len(waveGlyphs)-1)))
		clr := "\x1b[36m"
		if idx >= len(waveGlyphs)-2 {
			clr = "\x1b[96m"
		}
		b.WriteString(clr + waveGlyphs[idx] + "\x1b[0m")
	}
	return b.String()
}

func shimmerBar(done, total int64, tick, width int) string {
	if width <= 0 {
		width = 20
	}
	fill := 0
	if total > 0 && done > 0 {
		fill = int((done * int64(width)) / total)
		if fill > width {
			fill = width
		}
	}
	if fill == 0 {
		return "\x1b[2m" + strings.Repeat("─", width) + "\x1b[0m"
	}
	glint := tick % (fill + 2)
	var b strings.Builder
	if glint < fill {
		b.WriteString("\x1b[36m" + strings.Repeat("━", glint) + "\x1b[1;97m━\x1b[0m\x1b[36m" + strings.Repeat("━", fill-glint-1) + "\x1b[0m")
	} else {
		b.WriteString("\x1b[36m" + strings.Repeat("━", fill) + "\x1b[0m")
	}
	if fill < width {
		b.WriteString("\x1b[2m" + strings.Repeat("─", width-fill) + "\x1b[0m")
	}
	return b.String()
}

func waitFlavor(step, tick int) string {
	if step < 0 || step >= len(flavorNotes) {
		step = 0
	}
	list := flavorNotes[step]
	return list[(tick/40)%len(list)]
}

// RenderStepGPULoading draws an optimistic Step 1 skeleton matching the live GPU table layout.
func RenderStepGPULoading(w io.Writer, tick int) {
	var b bytes.Buffer
	spin := brailleSpin[tick%len(brailleSpin)]
	fmt.Fprintf(&b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m·\x1b[0m \x1b[36m%s\x1b[0m \x1b[2mconnecting\x1b[0m  %s\n", spin, waveMeter(tick))
	fmt.Fprint(&b, "  \x1b[2mStep 1 of 3 — Pick compute or resume running session\x1b[0m\n\n")
	fmt.Fprint(&b, "  \x1b[1;36m> \x1b[0m\x1b[1mAuto (best available GPU)\x1b[0m\n")
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&b, "    \x1b[2m···\x1b[0m           %s   \x1b[2m-- GB\x1b[0m\n", cometRail(tick+i*3, 12))
	}
	fmt.Fprint(&b, "\n  \x1b[2mUp/Down · Enter · Esc quit\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

// RunTaskAnimated runs fn while rendering a single fluid 80ms progress line in-place.
func RunTaskAnimated(ctx context.Context, out io.Writer, title string, fn func(setStage func(string)) error) error {
	var mu sync.Mutex
	stage := "starting"
	setStage := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			mu.Lock()
			stage = s
			mu.Unlock()
		}
	}
	done := make(chan error, 1)
	go func() { done <- fn(setStage) }()
	start, tick, i := time.Now(), time.NewTicker(80*time.Millisecond), 0
	defer tick.Stop()
	for {
		mu.Lock()
		st := stage
		mu.Unlock()
		el := formatElapsed(time.Since(start).Truncate(time.Second))
		fmt.Fprintf(out, "\r\x1b[K  \x1b[36m%s\x1b[0m \x1b[1m%s\x1b[0m  %s  %s  \x1b[2m%s · %s\x1b[0m",
			brailleSpin[i%len(brailleSpin)], title, cometRail(i, 16), waveMeter(i), st, el)
		select {
		case err := <-done:
			el = formatElapsed(time.Since(start).Truncate(time.Second))
			if err != nil {
				fmt.Fprintf(out, "\r\x1b[K  \x1b[31m✗\x1b[0m  %s \x1b[2m(%s)\x1b[0m\n", title, el)
				return err
			}
			fmt.Fprintf(out, "\r\x1b[K  \x1b[32m✓\x1b[0m  %s \x1b[2m(%s)\x1b[0m\n", title, el)
			return nil
		case <-ctx.Done():
			fmt.Fprintf(out, "\r\x1b[K  \x1b[33m!\x1b[0m  %s cancelled\n", title)
			return ctx.Err()
		case <-tick.C:
			i++
		}
	}
}

func formatETA(done, total, bps int64) string {
	if bps <= 0 || total <= done {
		return "--"
	}
	sec := (total - done) / bps
	return formatElapsed(time.Duration(sec) * time.Second)
}

func formatElapsed(d time.Duration) string {
	s := int(d.Seconds())
	if s < 0 {
		s = 0
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}
