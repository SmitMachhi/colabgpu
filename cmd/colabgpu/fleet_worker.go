// fleet_worker.go provisions, syncs, executes, pulls checkpoints, and tears down one fleet GPU.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

func runFleetWorker(ctx context.Context, cl *colab.Client, st colab.AccountStatus, o execJobOpts, idx int, wantGPU string, world int, fs *fleetState) error {
	start, id := time.Now(), fmt.Sprintf("w%d", idx+1)
	wctx, cancelWorker := context.WithCancel(ctx)
	defer cancelWorker()
	var userStopped atomic.Bool
	fs.setStopFn(idx, func() {
		userStopped.Store(true)
		cancelWorker()
	})
	logW := fs.logWriter(idx)
	rt, gpu, shape, err := provisionWithWaitEvents(wctx, cl, wantGPU, st, 1, o.wait, o.retryWait, healthPath(), logW, nil, func(ev ProvisionEvent) {
		fs.applyProv(idx, ev)
	})
	if err != nil {
		if userStopped.Load() {
			fs.finish(idx, "stopped", "stopped", 130, time.Since(start))
			return nil
		}
		fs.finish(idx, "failed", err.Error(), 4, time.Since(start))
		return exitError{code: 4, err: fmt.Errorf("%s: %w", id, err)}
	}
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{
		RuntimeName: rt.Name, GPU: gpu, Model: "exec:" + id, PID: os.Getpid(), CreatedAt: time.Now(),
	})
	defer teardownFleetWorker(cl, rt.Name, gpu, o.keep, fs, idx)

	ag, ok, aerr := setupFleetWorkerAgent(wctx, cl, rt, o.syncDir, gpu, shape, logW, idx, fs)
	if aerr != nil {
		if userStopped.Load() {
			fs.finish(idx, "stopped", "stopped", 130, time.Since(start))
			return nil
		}
		fs.finish(idx, "failed", aerr.Error(), 1, time.Since(start))
		return aerr
	}
	_ = ok
	return runFleetCommand(wctx, cl, rt, ag, o, idx, id, gpu, world, start, logW, fs, &userStopped)
}

func setupFleetWorkerAgent(ctx context.Context, cl *colab.Client, rt colab.Runtime, syncDir, gpu, shape string, logW io.Writer, idx int, fs *fleetState) (*colab.ExecAgent, bool, error) {
	tok, err := pqc.NewAPIKey()
	if err != nil {
		return nil, false, err
	}
	ag, _, err := colab.EnsureExecAgent(ctx, cl, rt, colab.DefaultAgentPort, tok, logW)
	if err != nil {
		return nil, false, err
	}
	saveExecSession(auth.DefaultDir(), execSession{
		RuntimeName: rt.Name, GPU: gpu, Shape: shape, AgentToken: tok, AgentPort: colab.DefaultAgentPort, UseSubpath: ag.UseSubpath, CreatedAt: time.Now(),
	})
	if syncDir != "" {
		n, serr := ag.SyncDir(ctx, syncDir, "/content/work")
		if serr != nil {
			return nil, false, serr
		}
		fs.appendLog(idx, fmt.Sprintf("synced %d files -> /content/work", n))
	}
	return ag, true, nil
}

func runFleetCommand(ctx context.Context, cl *colab.Client, rt colab.Runtime, ag *colab.ExecAgent, o execJobOpts, idx int, id, gpu string, world int, start time.Time, logW io.Writer, fs *fleetState, userStopped *atomic.Bool) error {
	jobCtx, cancelJob := context.WithCancel(ctx)
	defer cancelJob()
	jobID := colab.NewJobID()
	var stopOnce sync.Once
	fs.setStopFn(idx, func() {
		stopOnce.Do(func() {
			userStopped.Store(true)
			fs.appendLog(idx, "sending SIGINT for checkpoint save...")
			kctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			ag.Refresh(kctx, cl, rt, colab.DefaultAgentPort)
			_ = ag.Kill(kctx, jobID, "INT")
			cancel()
			time.AfterFunc(8*time.Second, cancelJob)
		})
	})

	rPath, lBase := parsePullSpec(o.pullSpec, "/content/work")
	stopKA := colab.StartKeepAlive(jobCtx, cl, rt, colab.DefaultKeepAliveInterval)
	defer stopKA()
	finalPull := runFleetPullLoop(jobCtx, ag, cl, rt, rPath, workerPullDst(lBase, id, true), 2*time.Minute, idx, fs)
	fs.setPhase(idx, "running", "running")

	env := workerEnv(o.env, idx, world, id, gpu, rt.Name)
	rc, runErr := ag.Run(jobCtx, colab.ExecRequest{ID: jobID, Cmd: o.cmdStr, CWD: "/content/work", Env: env}, logW, logW, func(g colab.GPUStat) {
		fs.updateGPU(idx, g)
	})
	fs.setPhase(idx, "pulling", "final checkpoint pull...")
	finalPull()
	if userStopped.Load() {
		fs.finish(idx, "stopped", "stopped", rc, time.Since(start))
		return nil
	}
	if runErr != nil {
		fs.finish(idx, "failed", runErr.Error(), 1, time.Since(start))
		return fmt.Errorf("%s: %w", id, runErr)
	}
	if rc != 0 {
		fs.finish(idx, "failed", fmt.Sprintf("exit %d", rc), rc, time.Since(start))
		return remoteExitError{code: rc}
	}
	fs.finish(idx, "done", "done", 0, time.Since(start))
	return nil
}

func runFleetPullLoop(ctx context.Context, ag *colab.ExecAgent, cl *colab.Client, rt colab.Runtime, rPath, lDst string, interval time.Duration, idx int, fs *fleetState) func() {
	if rPath == "" {
		return func() {}
	}
	var lastSince float64
	var mu sync.Mutex
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-t.C:
				pullFleetOnce(ctx, ag, cl, rt, rPath, lDst, &lastSince, &mu, idx, fs, false)
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		pullFleetOnce(context.Background(), ag, cl, rt, rPath, lDst, &lastSince, &mu, idx, fs, true)
	}
}

func pullFleetOnce(ctx context.Context, ag *colab.ExecAgent, cl *colab.Client, rt colab.Runtime, rPath, lDst string, lastSince *float64, mu *sync.Mutex, idx int, fs *fleetState, final bool) {
	mu.Lock()
	since := *lastSince
	mu.Unlock()
	ag.Refresh(ctx, cl, rt, colab.DefaultAgentPort)
	pctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	n, nextSince, err := ag.PullPath(pctx, rPath, lDst, since)
	cancel()
	if err != nil {
		if final {
			fs.appendLog(idx, fmt.Sprintf("pull warning: %v", err))
		}
		return
	}
	if nextSince > 0 {
		mu.Lock()
		*lastSince = nextSince
		mu.Unlock()
	}
	if n > 0 {
		fs.addPulled(idx, n)
		fs.appendLog(idx, fmt.Sprintf("pulled %d file(s) -> %s", n, lDst))
	}
}

func teardownFleetWorker(cl *colab.Client, rtName, gpu string, keep bool, fs *fleetState, idx int) {
	if keep {
		_ = colab.MarkDetached(colab.DefaultJournalPath(), rtName)
		fs.appendLog(idx, fmt.Sprintf("kept %s warm (%s)", catalog.ChipDisplayName(gpu), rtName))
		return
	}
	cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = cl.DeleteRuntime(cctx, rtName)
	_ = colab.RemoveLease(colab.DefaultJournalPath(), rtName)
	removeExecSessionFor(auth.DefaultDir(), rtName)
}
