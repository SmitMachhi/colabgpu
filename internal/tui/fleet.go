// fleet.go draws the flicker-free multi-GPU Fleet Cockpit TUI and final summary card.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

type FleetWorker struct {
	ID, WantGPU, GPU, Shape string
	Rank                    int
	State, Detail           string // waiting, syncing, running, pulling, done, failed, stopped
	Round                   int
	NextRetryAt             time.Time
	VRAMUsedMB, VRAMTotalMB int
	Util                    int
	ExitCode                int
	Duration                time.Duration
	PullDst                 string
	PulledFiles             int
	Logs                    []string
}

type FleetView struct {
	Cmd                           string
	StartedAt                     time.Time
	StartCU, LiveCU, BurnRate, MaxCU float64
	Selected, Scroll, Tick        int
	Stopping                      bool
	Workers                       []FleetWorker
}

// RenderFleet draws the synchronized multi-GPU fleet cockpit into one atomic frame.
func RenderFleet(w io.Writer, fv FleetView) {
	var b bytes.Buffer
	writeFleetHeader(&b, fv)
	fmt.Fprintln(&b)
	writeFleetWorkersCard(&b, fv)
	fmt.Fprintln(&b)
	writeFleetLogCard(&b, fv)
	if fv.Stopping {
		fmt.Fprint(&b, "\n  \x1b[33mStopping fleet · saving checkpoints (Ctrl+C again to force)\x1b[0m\n")
	} else {
		fmt.Fprintf(&b, "\n  \x1b[2mUp/Down switch worker · 1-%d jump · k stop worker · Ctrl+C save & stop all\x1b[0m\n", min(len(fv.Workers), 8))
	}
	flushInteractiveFrame(w, b.String())
}

func writeFleetHeader(b *bytes.Buffer, fv FleetView) {
	active := 0
	for _, wk := range fv.Workers {
		if wk.State == "running" || wk.State == "syncing" || wk.State == "pulling" {
			active++
		}
	}
	fmt.Fprintf(b, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m· Fleet (%d GPUs) · %d/%d active · %s\x1b[0m",
		len(fv.Workers), active, len(fv.Workers), formatElapsed(time.Since(fv.StartedAt)))
	if fv.LiveCU > 0 {
		fmt.Fprintf(b, " \x1b[2m·\x1b[0m \x1b[32m%.1f CU\x1b[0m", fv.LiveCU)
	}
	if fv.BurnRate > 0 {
		fmt.Fprintf(b, " \x1b[2m· %.1f CU/hr\x1b[0m", fv.BurnRate)
	}
	if fv.MaxCU > 0 {
		fmt.Fprintf(b, " \x1b[2m(max %.1f)\x1b[0m", fv.MaxCU)
	}
	fmt.Fprintf(b, "\n  \x1b[2mCmd:\x1b[0m %s\n", truncName(fv.Cmd, 66))
}

func writeFleetWorkersCard(b *bytes.Buffer, fv FleetView) {
	const maxRows = 5
	start := min(max(fv.Scroll, 0), max(0, len(fv.Workers)-maxRows))
	end := min(len(fv.Workers), start+maxRows)
	spin := brailleSpin[fv.Tick%len(brailleSpin)]
	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		lines = append(lines, formatFleetWorkerRow(fv.Workers[i], i == fv.Selected, spin))
	}
	title := fmt.Sprintf("Workers (%d)", len(fv.Workers))
	if len(fv.Workers) > maxRows {
		title = fmt.Sprintf("Workers %d-%d of %d", start+1, end, len(fv.Workers))
	}
	writeCardBox(b, title, lines)
}

func formatFleetWorkerRow(wk FleetWorker, selected bool, spin string) string {
	ptr, clr := "  ", ""
	if selected {
		ptr, clr = "\x1b[1;36m>\x1b[0m ", "\x1b[1m"
	}
	return fmt.Sprintf("%s%s %s%-3s\x1b[0m \x1b[36m%-13s\x1b[0m %s",
		ptr, fleetStateIcon(wk.State, spin), clr, wk.ID, truncName(fleetChipName(wk), 13), formatFleetStatus(wk))
}

func formatFleetStatus(wk FleetWorker) string {
	switch wk.State {
	case "running":
		bar, vram := thinRail(0, 8, "\x1b[2m"), " --/--G"
		if wk.VRAMTotalMB > 0 {
			bar = thinRail(max(1, (wk.VRAMUsedMB*8)/wk.VRAMTotalMB), 8, "\x1b[32m")
			vram = fmt.Sprintf("%4.1f/%-2.0fG", float64(wk.VRAMUsedMB)/1024, float64(wk.VRAMTotalMB)/1024)
		}
		tail := wk.Detail
		if len(wk.Logs) > 0 {
			tail = wk.Logs[len(wk.Logs)-1]
		}
		return fmt.Sprintf("%s %s %2d%%  \x1b[2m%s\x1b[0m", bar, vram, wk.Util, sanitizeFleetLine(tail, 24))
	case "waiting":
		if !wk.NextRetryAt.IsZero() {
			sec := max(0, int(time.Until(wk.NextRetryAt).Round(time.Second).Seconds()))
			return fmt.Sprintf("\x1b[33mretry in %ds\x1b[0m \x1b[2m(r%d)\x1b[0m", sec, max(1, wk.Round))
		}
		return "\x1b[2m" + sanitizeFleetLine(firstNonEmpty(wk.Detail, "dialing Colab..."), 34) + "\x1b[0m"
	case "done":
		return fmt.Sprintf("\x1b[32mdone\x1b[0m \x1b[2m· %s · %d pulled\x1b[0m", formatElapsed(wk.Duration), wk.PulledFiles)
	case "failed":
		return fmt.Sprintf("\x1b[31mexit %d\x1b[0m \x1b[2m· %s\x1b[0m", wk.ExitCode, sanitizeFleetLine(wk.Detail, 26))
	case "stopped":
		return fmt.Sprintf("\x1b[33mstopped\x1b[0m \x1b[2m· %s\x1b[0m", formatElapsed(wk.Duration))
	default:
		return "\x1b[36m" + sanitizeFleetLine(firstNonEmpty(wk.Detail, wk.State), 34) + "\x1b[0m"
	}
}

func writeFleetLogCard(b *bytes.Buffer, fv FleetView) {
	if len(fv.Workers) == 0 {
		return
	}
	wk := fv.Workers[min(max(fv.Selected, 0), len(fv.Workers)-1)]
	title := fmt.Sprintf("%s · %s · rank %d/%d", wk.ID, fleetChipName(wk), wk.Rank, len(fv.Workers))
	if wk.PullDst != "" {
		title += " · pull -> " + truncName(wk.PullDst, 22)
	}
	lines := make([]string, 0, 8)
	for _, l := range wk.Logs[max(0, len(wk.Logs)-8):] {
		lines = append(lines, sanitizeFleetLine(l, 68))
	}
	if len(lines) == 0 {
		lines = append(lines, "\x1b[2m"+sanitizeFleetLine(firstNonEmpty(wk.Detail, "waiting for output..."), 64)+"\x1b[0m", "", "")
	}
	writeCardBox(b, title, lines)
}

func fleetStateIcon(state, spin string) string {
	switch state {
	case "running":
		return "\x1b[32m●\x1b[0m"
	case "done":
		return "\x1b[32m✓\x1b[0m"
	case "failed":
		return "\x1b[31m✗\x1b[0m"
	case "stopped":
		return "\x1b[33m■\x1b[0m"
	default:
		return "\x1b[36m" + spin + "\x1b[0m"
	}
}

func fleetChipName(wk FleetWorker) string {
	g := firstNonEmpty(wk.GPU, wk.WantGPU)
	if strings.EqualFold(g, "auto") {
		return "Auto GPU"
	}
	return firstNonEmpty(catalog.ChipDisplayName(g), g)
}

func sanitizeFleetLine(s string, maxW int) string {
	if idx := strings.LastIndexByte(s, '\r'); idx >= 0 {
		s = s[idx+1:]
	}
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			for i += 2; i < len(s) && (s[i] < 0x40 || s[i] > 0x7e); i++ {
			}
			continue
		}
		if s[i] >= 0x20 {
			out.WriteByte(s[i])
		}
	}
	return truncName(strings.TrimSpace(out.String()), maxW)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
