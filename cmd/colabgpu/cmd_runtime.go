// cmd_runtime.go acquires, reuses, port-forwards, and budget-guards Colab runtimes for exec and shell.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
)

type execSession struct {
	RuntimeName string    `json:"runtime_name"`
	GPU         string    `json:"gpu"`
	Shape       string    `json:"shape,omitempty"`
	AgentToken  string    `json:"agent_token"`
	AgentPort   int       `json:"agent_port"`
	UseSubpath  bool      `json:"use_subpath,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type computeOpts struct {
	gpuMode, runtimeName, oauthPath, project, label string
	wait                                            bool
}

type computeRuntime struct {
	cl             *colab.Client
	rt             colab.Runtime
	gpu, shape     string
	agentToken     string
	startCU, rate  float64
	reused         bool
	deleteFn       func()
	detachFn       func()
}

func execSessionPath(dir string) string { return filepath.Join(dir, "exec_session.json") }

func saveExecSession(dir string, s execSession) {
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0700)
	if b, err := json.MarshalIndent(s, "", "  "); err == nil {
		_ = os.WriteFile(execSessionPath(dir), b, 0600)
	}
}

func loadExecSession(dir string) (execSession, bool) {
	raw, err := os.ReadFile(execSessionPath(dir))
	if err != nil {
		return execSession{}, false
	}
	var s execSession
	if json.Unmarshal(raw, &s) != nil || s.RuntimeName == "" {
		return execSession{}, false
	}
	return s, true
}

func removeExecSession(dir string) {
	if dir != "" {
		_ = os.Remove(execSessionPath(dir))
	}
}

func acquireComputeRuntime(ctx context.Context, opts computeOpts, errOut io.Writer) (computeRuntime, error) {
	cfg := authConfig(opts.oauthPath, opts.project, 2*time.Minute)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return computeRuntime{}, mapAuthErr(err)
	}
	cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	_, _ = colab.ReapStale(ctx, cl, colab.DefaultJournalPath())

	st, err := cl.FetchAccountStatus(ctx)
	if err != nil {
		return computeRuntime{}, err
	}
	if st.Tier == "FREE" {
		return computeRuntime{}, exitError{code: 3, err: errors.New("paid Google AI Pro / Colab Pro subscription required")}
	}
	rt, tok, reused := matchWarmCompute(st.ActiveRuntimes, opts.runtimeName, opts.gpuMode)
	gpu, shape := rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape
	if !reused {
		rt, gpu, shape, err = provisionWithWait(ctx, cl, opts.gpuMode, st, 1, opts.wait, 30*time.Second, errOut, nil)
		if err != nil {
			return computeRuntime{}, exitError{code: 4, err: err}
		}
	} else {
		fmt.Fprintf(errOut, "  Reusing active %s (%s)...\n", catalog.ChipDisplayName(gpu), shape)
	}
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{RuntimeName: rt.Name, GPU: gpu, Model: opts.label, CreatedAt: time.Now()})
	cr := computeRuntime{cl: cl, rt: rt, gpu: gpu, shape: shape, agentToken: tok, reused: reused}
	if st.CCU != nil {
		cr.startCU, cr.rate = st.CCU.CurrentBalance, st.CCU.ConsumptionRateHourly
	}
	cr.deleteFn = func() {
		cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = cl.DeleteRuntime(cctx, rt.Name)
		_ = colab.RemoveLease(colab.DefaultJournalPath(), rt.Name)
		removeExecSession(auth.DefaultDir())
	}
	cr.detachFn = func() { _ = colab.MarkDetached(colab.DefaultJournalPath(), rt.Name) }
	return cr, nil
}

func matchWarmCompute(active []colab.Runtime, wantName, wantGPU string) (colab.Runtime, string, bool) {
	saved, hasSaved := loadExecSession(auth.DefaultDir())
	if wantName != "" {
		for _, r := range active {
			if r.Name == wantName {
				if hasSaved && saved.RuntimeName == r.Name {
					return r, saved.AgentToken, true
				}
				return r, "", true
			}
		}
	}
	if hasSaved {
		for _, r := range active {
			if r.Name == saved.RuntimeName && gpuAllowed(r.RuntimeSpec.Accelerator, wantGPU) {
				return r, saved.AgentToken, true
			}
		}
	}
	for _, r := range active {
		if gpuAllowed(r.RuntimeSpec.Accelerator, wantGPU) {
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
