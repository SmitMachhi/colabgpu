// fleet_display.go drives the alt-screen ticker and raw keyboard shortcuts for the Fleet Cockpit.
package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func (s *fleetState) logWriter(idx int) io.Writer {
	return &fleetLineWriter{emit: func(line string) { s.appendLog(idx, line) }}
}

type fleetLineWriter struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	emit func(string)
}

func (w *fleetLineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			w.emit(w.buf.String())
			w.buf.Reset()
		} else {
			w.buf.WriteByte(b)
		}
	}
	return len(p), nil
}

func startFleetDisplay(ctx context.Context, st *fleetState, in io.Reader, errOut io.Writer, onStopAll func()) func() {
	if !st.tuiMode {
		return func() {}
	}
	inFile, ok := in.(*os.File)
	if !ok {
		return func() {}
	}
	endScreen, err := tui.BeginScreen(inFile, errOut)
	if err != nil {
		return func() {}
	}
	done, keyDone, stopCh := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go readFleetKeys(inFile, stopCh, keyDone, st, onStopAll)
	go renderFleetLoop(ctx, stopCh, done, st, errOut)
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stopCh)
			<-done
			<-keyDone
			endScreen()
		})
	}
}

func renderFleetLoop(ctx context.Context, stopCh <-chan struct{}, done chan<- struct{}, st *fleetState, errOut io.Writer) {
	defer close(done)
	tick := time.NewTicker(120 * time.Millisecond)
	defer tick.Stop()
	for {
		st.mu.Lock()
		st.view.Tick++
		st.mu.Unlock()
		tui.RenderFleet(errOut, st.snapshot())
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-tick.C:
		}
	}
}

func readFleetKeys(inFile *os.File, stopCh <-chan struct{}, keyDone chan<- struct{}, st *fleetState, onStopAll func()) {
	defer close(keyDone)
	var buf [32]byte
	for {
		select {
		case <-stopCh:
			return
		case <-time.After(40 * time.Millisecond):
		}
		if !tui.HasQueuedInput(inFile) {
			continue
		}
		n, err := inFile.Read(buf[:])
		if err != nil {
			return
		}
		handleFleetKey(buf[:n], st, onStopAll)
	}
}

func handleFleetKey(b []byte, st *fleetState, onStopAll func()) {
	k, raw := tui.DecodeInput(b)
	switch {
	case k == tui.KeyUp:
		st.moveSelection(-1, -1)
	case k == tui.KeyDown:
		st.moveSelection(1, -1)
	case k == tui.KeyQuit:
		go onStopAll()
	case k == tui.KeyChar && len(raw) == 1 && raw[0] >= '1' && raw[0] <= '8':
		st.moveSelection(0, int(raw[0]-'1'))
	case k == tui.KeyChar && len(raw) == 1 && (raw[0] == 'k' || raw[0] == 'K'):
		st.stopSelected()
	}
}
