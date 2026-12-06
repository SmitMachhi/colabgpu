// progress.go draws flicker-free loading animations and real-time deployment progress bars.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/colab"
)

type DeployView struct {
	Model, GPU, Shape  string
	StartedAt          time.Time
	Step               int
	VMHW               string
	File               string
	FileIdx, FileTotal int
	Done, Total, BPS   int64
	Note               string
	Tick               int
}

var deployStages = []string{
	"Preflight Hugging Face model",
	"Provision Colab GPU",
	"Prepare llama.cpp runtime",
	"Download GGUF weights",
	"Start llama-server & PQC API",
}

// RenderLoading draws an instant calm loading frame with an animated bar.
func RenderLoading(w io.Writer, title, detail string, tick int) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "\n  colabllm · %s\n\n", title)
	fmt.Fprintf(&b, "  %s  %s\n", pulseBar(tick, 18), detail)
	fmt.Fprint(&b, "\n  \x1b[2mCtrl+C to cancel\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

// RenderDeploy draws the live multi-step deployment dashboard with byte/speed/ETA bars.
func RenderDeploy(w io.Writer, d DeployView) {
	var b bytes.Buffer
	gpuLabel := d.GPU
	if d.Shape != "" {
		gpuLabel += " (" + d.Shape + ")"
	}
	elapsed := time.Since(d.StartedAt).Truncate(time.Second)
	fmt.Fprintf(&b, "\n  colabllm · Deploying %s on %s · %s\n\n", truncName(d.Model, 34), gpuLabel, formatElapsed(elapsed))
	if d.VMHW != "" {
		fmt.Fprintf(&b, "  \x1b[2m%s\x1b[0m\n\n", d.VMHW)
	}
	spin := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}[d.Tick%10]
	for i, lbl := range deployStages {
		switch {
		case i < d.Step:
			fmt.Fprintf(&b, "  \x1b[32m✓\x1b[0m  %s\n", lbl)
		case i == d.Step:
			fmt.Fprintf(&b, "  \x1b[36m%s\x1b[0m  \x1b[1m%s\x1b[0m\n", spin, lbl)
		default:
			fmt.Fprintf(&b, "  \x1b[2m·  %s\x1b[0m\n", lbl)
		}
	}
	fmt.Fprintln(&b)
	writeTransferBar(&b, d)
	if d.Note != "" {
		clr := "\x1b[2m"
		low := strings.ToLower(d.Note)
		if strings.Contains(low, "busy") || strings.Contains(low, "failed") || strings.Contains(low, "retry") {
			clr = "\x1b[33m"
		}
		fmt.Fprintf(&b, "  %s%s\x1b[0m\n", clr, truncName(d.Note, 74))
	}
	fmt.Fprint(&b, "\n  \x1b[2mEsc / Ctrl+C to cancel & free GPU\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

func writeTransferBar(b *bytes.Buffer, d DeployView) {
	if d.Total > 0 {
		pct := float64(d.Done) * 100 / float64(d.Total)
		if pct > 100 {
			pct = 100
		}
		fileTag := d.File
		if d.FileTotal > 1 {
			fileTag = fmt.Sprintf("%s (%d/%d)", truncName(d.File, 28), d.FileIdx, d.FileTotal)
		}
		fmt.Fprintf(b, "  %s %.0f%% · %s / %s", formatBar(d.Done, d.Total, 22), pct, formatBytesGB(d.Done), formatBytesGB(d.Total))
		if d.BPS > 0 {
			fmt.Fprintf(b, " · %.0f MB/s · ETA %s", float64(d.BPS)/1e6, formatETA(d.Done, d.Total, d.BPS))
		}
		fmt.Fprintln(b)
		if fileTag != "" {
			fmt.Fprintf(b, "  File: %s\n", fileTag)
		}
		return
	}
	fmt.Fprintf(b, "  %s working...\n", pulseBar(d.Tick, 22))
}

// FormatBar renders a Unicode progress bar [██████░░░░░░].
func formatBar(done, total int64, width int) string {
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
	return thinRail(fill, width, "\x1b[36m")
}

// FormatETA formats remaining transfer time from byte rate, or "--" if unknown.
func formatETA(done, total, bps int64) string {
	if bps <= 0 || total <= done {
		return "--"
	}
	sec := (total - done) / bps
	return formatElapsed(time.Duration(sec) * time.Second)
}

func pulseBar(tick, width int) string {
	const seg = 4
	span := width - seg
	if span < 1 {
		span = 1
	}
	pos := tick % (span * 2)
	if pos >= span {
		pos = (span * 2) - pos
	}
	return "\x1b[2m" + strings.Repeat("─", pos) + "\x1b[0m\x1b[36m" + strings.Repeat("━", seg) + "\x1b[0m\x1b[2m" + strings.Repeat("─", width-seg-pos) + "\x1b[0m"
}

func writeRunning(w io.Writer, running []colab.RunningRuntime) {
	if len(running) == 0 {
		return
	}
	fmt.Fprint(w, "\n  Running now\n")
	limit := len(running)
	if limit > 5 {
		limit = 5
	}
	for _, r := range running[:limit] {
		gpu := r.GPU
		if r.Shape == "SHAPE_HIGHMEM" {
			gpu += " High-RAM"
		}
		state := "\x1b[33m◐\x1b[0m no AI model serving"
		if len(r.Models) > 0 {
			state = "\x1b[32m●\x1b[0m " + truncName(strings.Join(r.Models, ", "), 38)
		}
		if r.BaseURL != "" {
			state += " (" + r.BaseURL + ")"
		}
		fmt.Fprintf(w, "    %-14s %s\n", gpu, state)
	}
}

func formatElapsed(d time.Duration) string {
	s := int(d.Seconds())
	if s < 0 {
		s = 0
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}
