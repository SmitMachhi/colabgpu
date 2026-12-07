// health.go tracks recent Colab GPU busy streaks with automatic cooldown decay.
package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const healthDecay = 15 * time.Minute

type GPUHealth struct {
	BusyStreak int       `json:"busy_streak"`
	LastBusy   time.Time `json:"last_busy,omitempty"`
	LastOK     time.Time `json:"last_ok,omitempty"`
}

// LoadHealth reads recorded GPU availability history, returning an empty map if missing or corrupt.
func LoadHealth(path string) map[string]GPUHealth {
	out := make(map[string]GPUHealth)
	if path == "" {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var parsed map[string]GPUHealth
	if json.Unmarshal(raw, &parsed) != nil || parsed == nil {
		return out
	}
	return parsed
}

// RecordGPUOutcome updates the busy streak or heals the health score for gpu in path.
func RecordGPUOutcome(path, gpu string, ok bool) {
	gpu = NormalizeGPUCode(gpu)
	if path == "" || gpu == "" {
		return
	}
	h := LoadHealth(path)
	cur := h[gpu]
	now := time.Now().UTC()
	if ok {
		cur.BusyStreak = 0
		cur.LastOK = now
	} else {
		cur.BusyStreak++
		cur.LastBusy = now
	}
	h[gpu] = cur
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return
	}
	if b, err := json.MarshalIndent(h, "", "  "); err == nil {
		_ = os.WriteFile(path, append(b, '\n'), 0600)
	}
}

// RankByHealth orders GPUs cleanly with lower active busy penalty first and cooled-down GPUs ahead of fresh busy ones.
func RankByHealth(ordered []string, h map[string]GPUHealth, now time.Time) []string {
	out := append([]string(nil), ordered...)
	if len(out) <= 1 || len(h) == 0 {
		return out
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sort.SliceStable(out, func(i, j int) bool {
		ei, pi := activePenalty(h, out[i], now)
		ej, pj := activePenalty(h, out[j], now)
		if pi != pj {
			return pi < pj
		}
		if pi > 0 && !ei.LastBusy.Equal(ej.LastBusy) {
			return ei.LastBusy.Before(ej.LastBusy)
		}
		return false
	})
	return out
}

func activePenalty(h map[string]GPUHealth, gpu string, now time.Time) (GPUHealth, int) {
	e, ok := h[NormalizeGPUCode(gpu)]
	if !ok || e.BusyStreak <= 0 || e.LastBusy.IsZero() {
		return e, 0
	}
	if now.Sub(e.LastBusy) > healthDecay || e.LastOK.After(e.LastBusy) {
		return e, 0
	}
	return e, e.BusyStreak
}
