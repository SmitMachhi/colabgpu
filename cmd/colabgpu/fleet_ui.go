// fleet_ui.go holds thread-safe FleetView state and line-buffered worker log routing.
package main

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

type fleetState struct {
	mu      sync.Mutex
	view    tui.FleetView
	stops   []func()
	tuiMode bool
	errOut  io.Writer
}

func newFleetState(cmd string, specs, pullDsts []string, startCU, burnRate, maxCU float64, errOut io.Writer, tuiMode bool) *fleetState {
	workers := make([]tui.FleetWorker, len(specs))
	for i, gpu := range specs {
		dst := ""
		if i < len(pullDsts) {
			dst = pullDsts[i]
		}
		workers[i] = tui.FleetWorker{
			ID: fmt.Sprintf("w%d", i+1), Rank: i, WantGPU: gpu,
			State: "waiting", Detail: "queued...", PullDst: dst,
		}
	}
	return &fleetState{
		view: tui.FleetView{
			Cmd: cmd, StartedAt: time.Now(), StartCU: startCU, LiveCU: startCU, BurnRate: burnRate, MaxCU: maxCU, Workers: workers,
		},
		stops: make([]func(), len(specs)), tuiMode: tuiMode, errOut: errOut,
	}
}

func (s *fleetState) snapshot() tui.FleetView {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.view
	cp.Workers = make([]tui.FleetWorker, len(s.view.Workers))
	for i, w := range s.view.Workers {
		w.Logs = append([]string(nil), w.Logs...)
		cp.Workers[i] = w
	}
	return cp
}

func (s *fleetState) moveSelection(delta, jump int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.view.Workers)
	if n == 0 {
		return
	}
	sel := s.view.Selected + delta
	if jump >= 0 && jump < n {
		sel = jump
	}
	sel = min(max(sel, 0), n-1)
	s.view.Selected = sel
	if sel < s.view.Scroll {
		s.view.Scroll = sel
	} else if sel >= s.view.Scroll+5 {
		s.view.Scroll = sel - 4
	}
}

func (s *fleetState) setStopFn(idx int, fn func()) {
	s.mu.Lock()
	s.stops[idx] = fn
	s.mu.Unlock()
}

func (s *fleetState) stopSelected() {
	s.mu.Lock()
	idx := s.view.Selected
	var fn func()
	if idx >= 0 && idx < len(s.stops) {
		fn = s.stops[idx]
	}
	s.mu.Unlock()
	if fn != nil {
		go fn()
	}
}

func (s *fleetState) hasRunningWorkers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.view.Workers {
		if w.State == "running" {
			return true
		}
	}
	return false
}

func (s *fleetState) stopAllWorkers() {
	s.mu.Lock()
	s.view.Stopping = true
	fns := append([]func(){}, s.stops...)
	s.mu.Unlock()
	for _, fn := range fns {
		if fn != nil {
			go fn()
		}
	}
}

func (s *fleetState) setLiveCCU(ccu *colab.CCUInfo) {
	if ccu == nil {
		return
	}
	s.mu.Lock()
	s.view.LiveCU, s.view.BurnRate = ccu.CurrentBalance, ccu.ConsumptionRateHourly
	s.mu.Unlock()
}

func (s *fleetState) applyProv(idx int, ev ProvisionEvent) {
	cur := gpuShapeLabel(ev.GPU, ev.Shape)
	s.mu.Lock()
	defer s.mu.Unlock()
	w := &s.view.Workers[idx]
	switch ev.Kind {
	case "try":
		w.State, w.Round, w.NextRetryAt, w.Detail = "waiting", ev.Round, time.Time{}, "dialing "+cur+"..."
	case "busy":
		w.Detail = cur + " busy"
	case "failed":
		w.Detail = ev.Detail
	case "pause":
		w.Round, w.NextRetryAt = ev.Round, time.Now().Add(ev.Pause)
	case "acquired":
		w.GPU, w.Shape, w.NextRetryAt, w.State, w.Detail = ev.GPU, ev.Shape, time.Time{}, "syncing", "starting agent..."
	}
}

func (s *fleetState) setPhase(idx int, state, detail string) {
	s.mu.Lock()
	s.view.Workers[idx].State, s.view.Workers[idx].Detail = state, detail
	s.mu.Unlock()
}

func (s *fleetState) addPulled(idx, n int) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	s.view.Workers[idx].PulledFiles += n
	s.mu.Unlock()
}

func (s *fleetState) finish(idx int, state, detail string, code int, dur time.Duration) {
	s.mu.Lock()
	w := &s.view.Workers[idx]
	w.State, w.Detail, w.ExitCode, w.Duration = state, detail, code, dur
	s.mu.Unlock()
}

func (s *fleetState) updateGPU(idx int, g colab.GPUStat) {
	s.mu.Lock()
	w := &s.view.Workers[idx]
	w.VRAMUsedMB, w.VRAMTotalMB, w.Util = g.VRAMUsedMB, g.VRAMTotalMB, g.Util
	s.mu.Unlock()
}

func (s *fleetState) appendLog(idx int, line string) {
	clean := strings.TrimRight(line, "\r\n")
	if clean == "" {
		return
	}
	s.mu.Lock()
	w := &s.view.Workers[idx]
	w.Logs = appendTail(w.Logs, clean, 60)
	lbl, emit, out := w.ID, !s.tuiMode, s.errOut
	if w.GPU != "" {
		lbl += " · " + catalog.ChipDisplayName(w.GPU)
	}
	s.mu.Unlock()
	if emit && out != nil {
		_, _ = fmt.Fprintf(out, "  [%s] %s\n", lbl, clean)
	}
}
