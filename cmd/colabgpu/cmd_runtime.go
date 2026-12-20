// cmd_runtime.go acquires, reuses, and budget-guards Colab runtimes for exec and shell.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
)

type computeOpts struct {
	gpuMode, runtimeName, oauthPath, project, label   string
	wait, forceNew, noAlloc, shareActive, gpuExplicit bool
}

type computeRuntime struct {
	cl            *colab.Client
	rt            colab.Runtime
	gpu, shape    string
	agentToken    string
	startCU, rate float64
	reused        bool
	deleteFn      func()
	detachFn      func()
}

func acquireComputeRuntime(ctx context.Context, opts computeOpts, errOut io.Writer) (computeRuntime, error) {
	cfg := authConfig(opts.oauthPath, opts.project, 2*time.Minute)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return computeRuntime{}, mapAuthErr(err)
	}
	cl := newColabClient(cfg, creds)
	_, _ = colab.ReapStale(ctx, cl, colab.DefaultJournalPath())
	st, err := cl.FetchAccountStatus(ctx)
	if err != nil {
		return computeRuntime{}, err
	}
	if st.Tier == "FREE" {
		return computeRuntime{}, exitError{code: 3, err: errors.New("paid Google AI Pro / Colab Pro subscription required")}
	}
	return acquireComputeWithClient(ctx, cl, st, opts, errOut)
}

func acquireComputeWithClient(ctx context.Context, cl *colab.Client, st colab.AccountStatus, opts computeOpts, errOut io.Writer) (computeRuntime, error) {
	wantName := strings.TrimSpace(opts.runtimeName)
	if wantName != "" && opts.forceNew {
		return computeRuntime{}, errors.New("--runtime and --new cannot be used together")
	}
	if opts.noAlloc && opts.forceNew {
		return computeRuntime{}, errors.New("--no-alloc and --new cannot be used together")
	}
	rt, tok, reused := matchWarmCompute(st.ActiveRuntimes, wantName, opts.gpuMode, opts.forceNew)
	if !reused && opts.shareActive && wantName == "" && !opts.forceNew {
		rt, tok, reused = matchAnyActiveCompute(st.ActiveRuntimes, opts.gpuMode, auth.DefaultDir())
	}
	gpu, shape := rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape
	if reused && wantName != "" && opts.gpuExplicit && !isAutoGPU(opts.gpuMode) && !gpuAllowed(gpu, opts.gpuMode) {
		return computeRuntime{}, fmt.Errorf("runtime %q is %s, not %s", wantName, catalog.ChipDisplayName(gpu), catalog.ChipDisplayName(opts.gpuMode))
	}
	if !reused {
		if err := checkNoImplicitAlloc(st.ActiveRuntimes, opts, auth.DefaultDir(), colab.DefaultJournalPath()); err != nil {
			return computeRuntime{}, err
		}
		var err error
		rt, gpu, shape, err = provisionWithWaitEvents(ctx, cl, opts.gpuMode, st, 1, opts.wait, 0, healthPath(), errOut, nil, nil)
		if err != nil {
			return computeRuntime{}, exitError{code: 4, err: err}
		}
	} else {
		fmt.Fprintf(errOut, "  Reusing active %s (%s)...\n", catalog.ChipDisplayName(gpu), shape)
	}
	return finishComputeRuntime(cl, st, rt, gpu, shape, tok, opts.label, reused, opts.shareActive), nil
}

func finishComputeRuntime(cl *colab.Client, st colab.AccountStatus, rt colab.Runtime, gpu, shape, tok, label string, reused, shareActive bool) computeRuntime {
	jPath := colab.DefaultJournalPath()
	owner := colab.ActiveLeasePID(jPath, rt.Name)
	ownsLease := !reused || (!shareActive && (owner == 0 || owner == os.Getpid()))
	if ownsLease {
		_ = colab.RecordLease(jPath, colab.Lease{
			RuntimeName: rt.Name, GPU: gpu, Model: label, PID: os.Getpid(), CreatedAt: time.Now(),
		})
	}
	cr := computeRuntime{cl: cl, rt: rt, gpu: gpu, shape: shape, agentToken: tok, reused: reused}
	if st.CCU != nil {
		cr.startCU, cr.rate = st.CCU.CurrentBalance, st.CCU.ConsumptionRateHourly
	}
	cr.deleteFn = func() {
		cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = cl.DeleteRuntime(cctx, rt.Name)
		_ = colab.RemoveLease(jPath, rt.Name)
		removeExecSessionFor(auth.DefaultDir(), rt.Name)
	}
	cr.detachFn = func() {
		if ownsLease {
			_ = colab.MarkDetached(jPath, rt.Name)
		}
	}
	return cr
}

func checkNoImplicitAlloc(active []colab.Runtime, opts computeOpts, dir, jPath string) error {
	if wantName := strings.TrimSpace(opts.runtimeName); wantName != "" {
		return fmt.Errorf("runtime %q is not active (expired or deleted; omit --runtime to provision a new GPU)", wantName)
	}
	if opts.noAlloc {
		return fmt.Errorf("no active Colab runtime matching %s (omit --no-alloc or pass --new -g <GPU> to provision)", firstNonEmpty(opts.gpuMode, "auto"))
	}
	if opts.forceNew || opts.gpuExplicit {
		return nil
	}
	self := os.Getpid()
	for _, r := range active {
		if owner := colab.ActiveLeasePID(jPath, r.Name); gpuAllowed(r.RuntimeSpec.Accelerator, opts.gpuMode) && owner > 0 && owner != self {
			return fmt.Errorf("active %s runtime %q is in use by PID %d (pass --runtime %s to share it, or --new -g <GPU> to provision another)",
				catalog.ChipDisplayName(r.RuntimeSpec.Accelerator), r.Name, owner, r.Name)
		}
	}
	if latest, ok := loadLatestExecSession(dir); ok {
		gpuHint := firstNonEmpty(latest.GPU, "auto")
		return fmt.Errorf("previous %s runtime %q is no longer active (pass --new -g %s to provision a new GPU)",
			catalog.ChipDisplayName(gpuHint), latest.RuntimeName, gpuHint)
	}
	return nil
}

func matchWarmCompute(active []colab.Runtime, wantName, wantGPU string, forceNew bool) (colab.Runtime, string, bool) {
	return matchWarmComputePaths(active, wantName, wantGPU, forceNew, auth.DefaultDir(), colab.DefaultJournalPath())
}

func matchWarmComputePaths(active []colab.Runtime, wantName, wantGPU string, forceNew bool, dir, jPath string) (colab.Runtime, string, bool) {
	wantName = strings.TrimSpace(wantName)
	if wantName != "" {
		for _, r := range active {
			if r.Name == wantName {
				s, _ := loadExecSessionFor(dir, r.Name)
				return r, s.AgentToken, true
			}
		}
		return colab.Runtime{}, "", false
	}
	if forceNew {
		return colab.Runtime{}, "", false
	}
	return selectWarmRuntime(active, wantGPU, dir, jPath, true)
}

func matchAnyActiveCompute(active []colab.Runtime, wantGPU, dir string) (colab.Runtime, string, bool) {
	return selectWarmRuntime(active, wantGPU, dir, "", false)
}

func selectWarmRuntime(active []colab.Runtime, wantGPU, dir, jPath string, checkOwner bool) (colab.Runtime, string, bool) {
	self := os.Getpid()
	eligible := func(r colab.Runtime) bool {
		if !gpuAllowed(r.RuntimeSpec.Accelerator, wantGPU) {
			return false
		}
		if !checkOwner {
			return true
		}
		owner := colab.ActiveLeasePID(jPath, r.Name)
		return owner == 0 || owner == self
	}
	if latest, ok := loadLatestExecSession(dir); ok {
		for _, r := range active {
			if r.Name == latest.RuntimeName && eligible(r) {
				return r, latest.AgentToken, true
			}
		}
	}
	for _, r := range active {
		if eligible(r) {
			s, _ := loadExecSessionFor(dir, r.Name)
			return r, s.AgentToken, true
		}
	}
	return colab.Runtime{}, "", false
}
