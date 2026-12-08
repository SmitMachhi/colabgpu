// progress.go draws flicker-free loading animations and real-time deployment progress bars.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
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
	Attempts           []string
	ActiveTry          string
	ActiveNext         string
	Round              int
	PauseTotal         time.Duration
	NextRetryAt        time.Time
	NextGPU            string
}

var deployStages = []string{
	"Preflight Hugging Face model",
	"Provision Colab GPU",
	"Prepare llama.cpp runtime",
	"Download GGUF weights",
	"Start llama-server & PQC API",
}

// RenderLoading draws an instant calm loading frame with an animated comet bar and waveform.
func RenderLoading(w io.Writer, title, detail string, tick int) {
	var b bytes.Buffer
	spin := brailleSpin[tick%len(brailleSpin)]
	fmt.Fprintf(&b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m·\x1b[0m %s\n\n", title)
	fmt.Fprintf(&b, "  \x1b[36m%s\x1b[0m %s  %s  \x1b[2m%s\x1b[0m\n", spin, cometRail(tick, 20), waveMeter(tick), detail)
	fmt.Fprint(&b, "\n  \x1b[2mCtrl+C to cancel\x1b[0m\n")
	flushInteractiveFrame(w, b.String())
}

// RenderDeploy draws the live multi-step deployment dashboard with byte/speed/ETA bars.
func RenderDeploy(w io.Writer, d DeployView) {
	var b bytes.Buffer
	gpuLabel := catalog.ChipDisplayName(d.GPU)
	if gpuLabel == "" {
		gpuLabel = d.GPU
	}
	if d.Shape != "" {
		gpuLabel += " (" + d.Shape + ")"
	}
	elapsed := time.Since(d.StartedAt).Truncate(time.Second)
	fmt.Fprintf(&b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m·\x1b[0m Deploying \x1b[36m%s\x1b[0m on \x1b[32m%s\x1b[0m \x1b[2m· %s\x1b[0m\n\n", truncName(d.Model, 34), gpuLabel, formatElapsed(elapsed))
	if d.VMHW != "" {
		fmt.Fprintf(&b, "  \x1b[2m%s\x1b[0m\n\n", d.VMHW)
	}
	spin := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}[d.Tick%10]
	for i, lbl := range deployStagesFor(d) {
		switch {
		case i < d.Step:
			fmt.Fprintf(&b, "  \x1b[32m✓\x1b[0m  %s\n", lbl)
		case i == d.Step:
			fmt.Fprintf(&b, "  \x1b[36m%s\x1b[0m  \x1b[1m%s\x1b[0m\n", spin, lbl)
		default:
			fmt.Fprintf(&b, "  \x1b[2m·  %s\x1b[0m\n", lbl)
		}
	}
	if d.Step <= 1 && (len(d.Attempts) > 0 || d.ActiveTry != "") {
		writeAttemptTrail(&b, d, spin)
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
		fmt.Fprintf(b, "  %s \x1b[36m%.0f%%\x1b[0m \x1b[2m· %s / %s\x1b[0m", shimmerBar(d.Done, d.Total, d.Tick, 22), pct, formatBytesGB(d.Done), formatBytesGB(d.Total))
		if d.BPS > 0 {
			fmt.Fprintf(b, " \x1b[2m·\x1b[0m \x1b[32m%.0f MB/s\x1b[0m %s \x1b[2m· ETA %s\x1b[0m", float64(d.BPS)/1e6, waveMeter(d.Tick), formatETA(d.Done, d.Total, d.BPS))
		}
		fmt.Fprintln(b)
		if fileTag != "" {
			fmt.Fprintf(b, "  \x1b[2mFile:\x1b[0m %s\n", fileTag)
		}
		return
	}
	if !d.NextRetryAt.IsZero() {
		writePauseBar(b, d)
		return
	}
	flavor := waitFlavor(d.Step, d.Tick)
	if d.ActiveTry != "" {
		flavor = "Dialing " + d.ActiveTry + " on Colab..."
	}
	fmt.Fprintf(b, "  %s  %s  \x1b[2m%s\x1b[0m\n", cometRail(d.Tick, 22), waveMeter(d.Tick), flavor)
}

func writeAttemptTrail(b *bytes.Buffer, d DeployView, spin string) {
	maxPast := 5
	if d.ActiveTry != "" {
		maxPast = 4
	}
	start := 0
	if len(d.Attempts) > maxPast {
		start = len(d.Attempts) - maxPast
	}
	fmt.Fprintln(b)
	for _, line := range d.Attempts[start:] {
		fmt.Fprintf(b, "     %s\n", line)
	}
	if d.ActiveTry != "" {
		if d.ActiveNext != "" {
			fmt.Fprintf(b, "     \x1b[36m%s\x1b[0m  \x1b[1mTrying %s...\x1b[0m \x1b[2m· next:\x1b[0m \x1b[36m%s\x1b[0m\n", spin, d.ActiveTry, d.ActiveNext)
		} else {
			fmt.Fprintf(b, "     \x1b[36m%s\x1b[0m  \x1b[1mTrying %s...\x1b[0m\n", spin, d.ActiveTry)
		}
	}
}

func writePauseBar(b *bytes.Buffer, d DeployView) {
	const width = 16
	rem := time.Until(d.NextRetryAt)
	if rem < 0 {
		rem = 0
	}
	fill := width
	if d.PauseTotal > 0 {
		frac := float64(d.PauseTotal-rem) / float64(d.PauseTotal)
		if frac < 0 {
			frac = 0
		}
		fill = int(math.Round(frac * width))
	}
	nextName := catalog.ChipDisplayName(d.NextGPU)
	if nextName == "" {
		nextName = "next GPU"
	}
	fmt.Fprintf(b, "  %s  \x1b[33mpausing %ds\x1b[0m \x1b[2m· continuing on\x1b[0m \x1b[36m%s\x1b[0m \x1b[2m(round %d)\x1b[0m\n",
		thinRail(fill, width, "\x1b[33m"), int(math.Ceil(rem.Seconds())), nextName, d.Round+1)
}

func writeRunning(w io.Writer, running []colab.RunningRuntime) {
	if len(running) == 0 {
		return
	}
	fmt.Fprint(w, "\n  \x1b[2mRunning now\x1b[0m\n")
	limit := len(running)
	if limit > 5 {
		limit = 5
	}
	for _, r := range running[:limit] {
		gpu := catalog.ChipDisplayName(r.GPU)
		if r.Shape == "SHAPE_HIGHMEM" {
			gpu += " High-RAM"
		}
		state := "\x1b[33m◐\x1b[0m no AI model serving"
		if len(r.Models) > 0 {
			state = "\x1b[32m●\x1b[0m " + truncName(strings.Join(r.Models, ", "), 38)
		} else if r.ActiveJob != "" {
			state = "\x1b[36m●\x1b[0m running " + truncName(r.ActiveJob, 34)
		}
		if r.BaseURL != "" {
			state += " \x1b[36m(" + r.BaseURL + ")\x1b[0m"
		}
		fmt.Fprintf(w, "    \x1b[1m%-14s\x1b[0m %s\n", gpu, state)
	}
}
