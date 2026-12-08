// fleet_summary.go prints the post-run summary card after leaving the Fleet Cockpit alt-screen.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"
)

// RenderFleetSummary prints the final multi-GPU run summary after leaving alt-screen.
func RenderFleetSummary(w io.Writer, fv FleetView) {
	if w == nil || len(fv.Workers) == 0 {
		return
	}
	lines, okCount := make([]string, 0, len(fv.Workers)+1), 0
	for _, wk := range fv.Workers {
		if wk.State == "done" {
			okCount++
		}
		lines = append(lines, formatFleetSummaryLine(wk))
	}
	if fv.StartCU > 0 && fv.LiveCU > 0 && fv.StartCU >= fv.LiveCU {
		lines = append(lines, fmt.Sprintf("\x1b[2mCU spent:\x1b[0m %.2f  \x1b[2m· Remaining:\x1b[0m %.1f CU", fv.StartCU-fv.LiveCU, fv.LiveCU))
	}
	fmt.Fprintln(w)
	var b bytes.Buffer
	writeCardBox(&b, fmt.Sprintf("Fleet complete · %d/%d succeeded · %s", okCount, len(fv.Workers), formatElapsed(time.Since(fv.StartedAt))), lines)
	_, _ = w.Write(b.Bytes())
}

func formatFleetSummaryLine(wk FleetWorker) string {
	icon, st, note := fleetStateIcon(wk.State, "·"), wk.State, ""
	if wk.State == "failed" {
		st = fmt.Sprintf("exit %d (%s)", wk.ExitCode, sanitizeFleetLine(wk.Detail, 24))
	} else if len(wk.Logs) > 0 {
		maxW := 32
		if wk.PullDst != "" {
			maxW = 24
		}
		note = fmt.Sprintf(" \x1b[2m· %s\x1b[0m", sanitizeFleetLine(wk.Logs[len(wk.Logs)-1], maxW))
	}
	if wk.PullDst != "" {
		note += fmt.Sprintf(" · %d file(s) -> %s", wk.PulledFiles, truncName(wk.PullDst, 22))
	}
	return fmt.Sprintf("%s %-3s %-13s %-8s %s%s", icon, wk.ID, truncName(fleetChipName(wk), 13), st, formatElapsed(wk.Duration), note)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
