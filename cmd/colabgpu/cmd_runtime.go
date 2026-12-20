// cmd_runtime.go acquires, reuses, port-forwards, and budget-guards Colab runtimes for exec and shell.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
)

type computeOpts struct {
	gpuMode, runtimeName, oauthPath, project, label string
	wait, forceNew                                  bool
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
	rt, tok, reused := matchWarmCompute(st.ActiveRuntimes, wantName, opts.gpuMode, opts.forceNew)
	gpu, shape := rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape
	if !reused {
		if wantName != "" {
			return computeRuntime{}, fmt.Errorf("runtime %q is not active (expired or deleted; omit --runtime to provision a new GPU)", wantName)
		}
		var err error
		rt, gpu, shape, err = provisionWithWaitEvents(ctx, cl, opts.gpuMode, st, 1, opts.wait, 0, healthPath(), errOut, nil, nil)
		if err != nil {
			return computeRuntime{}, exitError{code: 4, err: err}
		}
	} else {
		fmt.Fprintf(errOut, "  Reusing active %s (%s)...\n", catalog.ChipDisplayName(gpu), shape)
	}
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{
		RuntimeName: rt.Name, GPU: gpu, Model: opts.label, PID: os.Getpid(), CreatedAt: time.Now(),
	})
	cr := computeRuntime{cl: cl, rt: rt, gpu: gpu, shape: shape, agentToken: tok, reused: reused}
	if st.CCU != nil {
		cr.startCU, cr.rate = st.CCU.CurrentBalance, st.CCU.ConsumptionRateHourly
	}
	cr.deleteFn = func() {
		cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = cl.DeleteRuntime(cctx, rt.Name)
		_ = colab.RemoveLease(colab.DefaultJournalPath(), rt.Name)
		removeExecSessionFor(auth.DefaultDir(), rt.Name)
	}
	cr.detachFn = func() { _ = colab.MarkDetached(colab.DefaultJournalPath(), rt.Name) }
	return cr, nil
}

func matchWarmCompute(active []colab.Runtime, wantName, wantGPU string, forceNew bool) (colab.Runtime, string, bool) {
	dir, jPath := auth.DefaultDir(), colab.DefaultJournalPath()
	return matchWarmComputePaths(active, wantName, wantGPU, forceNew, dir, jPath)
}

func matchWarmComputePaths(active []colab.Runtime, wantName, wantGPU string, forceNew bool, dir, jPath string) (colab.Runtime, string, bool) {
	wantName = strings.TrimSpace(wantName)
	if wantName != "" {
		for _, r := range active {
			if r.Name == wantName {
				if s, ok := loadExecSessionFor(dir, r.Name); ok {
					return r, s.AgentToken, true
				}
				return r, "", true
			}
		}
		return colab.Runtime{}, "", false
	}
	if forceNew {
		return colab.Runtime{}, "", false
	}
	self := os.Getpid()
	latest, hasLatest := loadLatestExecSession(dir)
	if hasLatest {
		for _, r := range active {
			owner := colab.ActiveLeasePID(jPath, r.Name)
			if r.Name == latest.RuntimeName && gpuAllowed(r.RuntimeSpec.Accelerator, wantGPU) && (owner == 0 || owner == self) {
				return r, latest.AgentToken, true
			}
		}
	}
	for _, r := range active {
		owner := colab.ActiveLeasePID(jPath, r.Name)
		if gpuAllowed(r.RuntimeSpec.Accelerator, wantGPU) && (owner == 0 || owner == self) {
			if s, ok := loadExecSessionFor(dir, r.Name); ok {
				return r, s.AgentToken, true
			}
			return r, "", true
		}
	}
	return colab.Runtime{}, "", false
}

func startForwardProxy(ctx context.Context, cl *colab.Client, rt colab.Runtime, remotePort int, errOut io.Writer) (colab.ProxyInfo, context.CancelFunc, error) {
	pctx, cancel := context.WithCancel(ctx)
	fwdRT := rt
	subpath := false
	if pc, err := cl.FetchPortProxyToken(ctx, rt, remotePort); err == nil && pc.URL != "" {
		fwdRT.ConnectionInfo = pc
	} else {
		subpath = true
	}
	seed := colab.ProxyInfo{
		Model: fmt.Sprintf("port:%d", remotePort), GPU: rt.RuntimeSpec.Accelerator, Shape: rt.RuntimeSpec.Shape,
		RuntimeName: rt.Name, UseSubpathProxy: subpath, RemotePort: remotePort, StartedAt: time.Now(),
	}
	info, err := colab.StartProxy(pctx, cl, fwdRT, seed, "", remotePort, 0, 0, cancel)
	if err != nil {
		info, err = colab.StartProxy(pctx, cl, fwdRT, seed, "", 0, 0, 0, cancel)
	}
	if err != nil {
		cancel()
		return colab.ProxyInfo{}, nil, err
	}
	fmt.Fprintf(errOut, "  Forward :%d -> %s (TLS 1.3 X25519MLKEM768 · Bearer %s · CA %s)\n", remotePort, info.LocalURL, info.APIKey, info.CACertPath)
	return info, cancel, nil
}

func watchMaxCU(ctx context.Context, cl *colab.Client, maxCU, startCU float64, poll time.Duration, onExceeded func(float64)) {
	if maxCU <= 0 || startCU <= 0 || cl == nil || onExceeded == nil {
		return
	}
	if poll <= 0 {
		poll = 60 * time.Second
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	var once sync.Once
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			ccu, err := cl.FetchCCUInfo(qctx)
			cancel()
			if err == nil && ccu != nil {
				if spent := startCU - ccu.CurrentBalance; spent >= maxCU {
					once.Do(func() { onExceeded(spent) })
					return
				}
			}
		}
	}
}
