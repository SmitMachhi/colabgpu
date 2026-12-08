// cmd_exec_fleet.go orchestrates concurrent multi-GPU exec fleets with shared budget protection.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func executeFleetJob(ctx context.Context, o execJobOpts, specs []string, in io.Reader, errOut io.Writer) error {
	cfg := authConfig(o.oauthPath, o.project, 2*time.Minute)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return mapAuthErr(err)
	}
	cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	_, _ = colab.ReapStale(ctx, cl, colab.DefaultJournalPath())

	st, err := cl.FetchAccountStatus(ctx)
	if err != nil {
		return err
	}
	if st.Tier == "FREE" {
		return exitError{code: 3, err: errors.New("paid Google AI Pro / Colab Pro subscription required")}
	}
	return runFleetWithClient(ctx, cl, st, o, specs, 1500*time.Millisecond, in, errOut)
}

func runFleetWithClient(ctx context.Context, cl *colab.Client, st colab.AccountStatus, o execJobOpts, specs []string, stagger time.Duration, in io.Reader, errOut io.Writer) error {
	_, baseDst := parsePullSpec(o.pullSpec, "/content/work")
	pullDsts := make([]string, len(specs))
	for i := range specs {
		pullDsts[i] = workerPullDst(baseDst, fmt.Sprintf("w%d", i+1), true)
	}
	var startCU, burnRate float64
	if st.CCU != nil {
		startCU, burnRate = st.CCU.CurrentBalance, st.CCU.ConsumptionRateHourly
	}
	fs := newFleetState(o.cmdStr, specs, pullDsts, startCU, burnRate, o.maxCU, errOut, isTTY(in) && isTTYOut(errOut))
	fleetCtx, cancelFleet := context.WithCancel(ctx)
	defer cancelFleet()

	stopAll, cleanupCtrl := watchFleetControl(fleetCtx, cl, st, o.maxCU, startCU, fs, cancelFleet)
	defer cleanupCtrl()
	stopUI := startFleetDisplay(fleetCtx, fs, in, errOut, stopAll)
	defer stopUI()

	errs := make([]error, len(specs))
	var wg sync.WaitGroup
	for i, gpuWant := range specs {
		wg.Add(1)
		go func(idx int, want string) {
			defer wg.Done()
			if waitStagger(fleetCtx, stagger, idx) {
				errs[idx] = runFleetWorker(fleetCtx, cl, st, o, idx, want, len(specs), fs)
			} else {
				fs.finish(idx, "stopped", "cancelled", 130, 0)
			}
		}(i, gpuWant)
	}
	wg.Wait()
	if st.CCU != nil {
		qctx, qcancel := context.WithTimeout(context.Background(), 3*time.Second)
		if ccu, qerr := cl.FetchCCUInfo(qctx); qerr == nil {
			fs.setLiveCCU(ccu)
		}
		qcancel()
	}
	stopUI()
	tui.RenderFleetSummary(errOut, fs.snapshot())
	return firstFleetErr(errs)
}

func waitStagger(ctx context.Context, stagger time.Duration, idx int) bool {
	if stagger <= 0 || idx <= 0 {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(time.Duration(idx) * stagger):
		return true
	}
}

func watchFleetControl(ctx context.Context, cl *colab.Client, st colab.AccountStatus, maxCU, startCU float64, fs *fleetState, cancelAll context.CancelFunc) (func(), func()) {
	sigCh, doneCh := make(chan os.Signal, 2), make(chan struct{})
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	var stopOnce sync.Once
	triggerAll := func() {
		stopOnce.Do(func() {
			hadRunning := fs.hasRunningWorkers()
			fs.stopAllWorkers()
			if !hadRunning {
				cancelAll()
				return
			}
			time.AfterFunc(10*time.Second, cancelAll)
		})
	}
	wctx, cancelWatch := context.WithCancel(ctx)
	go watchMaxCU(wctx, cl, maxCU, startCU, 30*time.Second, func(spent float64) {
		fs.appendLog(0, fmt.Sprintf("budget guard reached (%.1f/%.1f CU) — saving checkpoints...", spent, maxCU))
		triggerAll()
	})
	if st.CCU != nil {
		go pollFleetCU(wctx, cl, fs)
	}
	go routeFleetSignals(sigCh, doneCh, triggerAll, cancelAll)
	return triggerAll, func() { signal.Stop(sigCh); cancelWatch(); close(doneCh) }
}

func routeFleetSignals(sigCh <-chan os.Signal, doneCh <-chan struct{}, onFirst, onSecond func()) {
	first := true
	for {
		select {
		case <-doneCh:
			return
		case <-sigCh:
			if first {
				first = false
				go onFirst()
			} else {
				onSecond()
				return
			}
		}
	}
}

func pollFleetCU(ctx context.Context, cl *colab.Client, fs *fleetState) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			ccu, err := cl.FetchCCUInfo(qctx)
			cancel()
			if err == nil {
				fs.setLiveCCU(ccu)
			}
		}
	}
}

func firstFleetErr(errs []error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func isTTYOut(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}
