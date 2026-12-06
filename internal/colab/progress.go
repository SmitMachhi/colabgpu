// progress.go parses structured [colabgpu:progress] telemetry emitted by boot_llama.py.
package colab

import (
	"encoding/json"
	"fmt"
	"strings"
)

const progressPrefix = "[colabgpu:progress] "

type BootEvent struct {
	Stage  string  `json:"stage"`
	Label  string  `json:"label,omitempty"`
	File   string  `json:"file,omitempty"`
	GPU    string  `json:"gpu,omitempty"`
	Detail string  `json:"detail,omitempty"`
	Done   int64   `json:"done,omitempty"`
	Total  int64   `json:"total,omitempty"`
	BPS    int64   `json:"bps,omitempty"`
	Idx    int     `json:"idx,omitempty"`
	Of     int     `json:"of,omitempty"`
	VRAMGB float64 `json:"vram_gb,omitempty"`
	RAMGB  float64 `json:"ram_gb,omitempty"`
	DiskGB float64 `json:"disk_gb,omitempty"`
}

// ParseProgressLine extracts a BootEvent from a log line if it carries structured telemetry.
func ParseProgressLine(line string) (BootEvent, bool) {
	i := strings.Index(line, progressPrefix)
	if i < 0 {
		return BootEvent{}, false
	}
	raw := strings.TrimSpace(line[i+len(progressPrefix):])
	var ev BootEvent
	if json.Unmarshal([]byte(raw), &ev) != nil || ev.Stage == "" {
		return BootEvent{}, false
	}
	return ev, true
}

// FormatEventLine turns a BootEvent into a concise single-line CLI progress string.
func FormatEventLine(ev BootEvent) string {
	switch ev.Stage {
	case "hardware":
		return fmt.Sprintf("VM: %s · %.1fGB VRAM · %.1fGB RAM · %.1fGB disk", ev.GPU, ev.VRAMGB, ev.RAMGB, ev.DiskGB)
	case "select":
		return fmt.Sprintf("Selected %d file(s), %.1f GB: %s", ev.Of, float64(ev.Total)/1e9, ev.File)
	case "runtime", "download":
		if ev.Total > 0 {
			pct := float64(ev.Done) * 100 / float64(ev.Total)
			return fmt.Sprintf("%s %s (%.0f%% · %.0f MB/s)", ev.Stage, ev.File, pct, float64(ev.BPS)/1e6)
		}
		return fmt.Sprintf("%s %s", ev.Stage, ev.Detail)
	case "load":
		return ev.Detail
	default:
		return ev.Detail
	}
}
