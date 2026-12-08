// cmd_reuse.go detects running Colab runtimes/models and attaches local PQC proxies without rebooting.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
)

type runtimeHandles struct {
	info     colab.ProxyInfo
	deleteFn func()
	detachFn func()
	reused   bool
}

func findReusableRuntime(ctx context.Context, cl *colab.Client, active []colab.Runtime, wantModel, wantGPU, wantRuntime string) (rt colab.Runtime, readyModel, found bool) {
	if len(active) == 0 {
		return colab.Runtime{}, false, false
	}
	running := colab.ProbeRunningRuntimes(ctx, cl, active, nil)
	if wantRuntime != "" {
		return matchByName(active, running, wantRuntime, wantModel)
	}
	if rt, ok := matchServingModel(active, running, wantModel, wantGPU); ok {
		return rt, true, true
	}
	for _, r := range active {
		if owner := colab.ActiveLeasePID(colab.DefaultJournalPath(), r.Name); owner > 0 && owner != os.Getpid() {
			continue
		}
		if gpuAllowed(r.RuntimeSpec.Accelerator, wantGPU) {
			return r, false, true
		}
	}
	return colab.Runtime{}, false, false
}

func matchByName(active []colab.Runtime, running []colab.RunningRuntime, name, wantModel string) (colab.Runtime, bool, bool) {
	for i, r := range active {
		if r.Name != name {
			continue
		}
		for _, m := range running[i].Models {
			if strings.EqualFold(m, wantModel) {
				return r, true, true
			}
		}
		return r, false, true
	}
	return colab.Runtime{}, false, false
}

func matchServingModel(active []colab.Runtime, running []colab.RunningRuntime, wantModel, wantGPU string) (colab.Runtime, bool) {
	for i, r := range active {
		if !gpuAllowed(r.RuntimeSpec.Accelerator, wantGPU) {
			continue
		}
		for _, m := range running[i].Models {
			if strings.EqualFold(m, wantModel) {
				return r, true
			}
		}
	}
	return colab.Runtime{}, false
}

func gpuAllowed(actual, want string) bool {
	w := catalog.NormalizeGPUCode(want)
	return w == "" || strings.EqualFold(w, "auto") || strings.EqualFold(actual, w)
}

func makeRuntimeHandles(cl *colab.Client, cancelAll context.CancelFunc, info colab.ProxyInfo, reused bool) runtimeHandles {
	rtName := info.RuntimeName
	delFn := func() {
		if cancelAll != nil {
			cancelAll()
		}
		cctx, c := context.WithTimeout(context.Background(), 15*time.Second)
		defer c()
		_ = cl.DeleteRuntime(cctx, rtName)
		_ = colab.RemoveLease(colab.DefaultJournalPath(), rtName)
	}
	detFn := func() {
		_ = colab.MarkDetached(colab.DefaultJournalPath(), rtName)
		if cancelAll != nil {
			cancelAll()
		}
	}
	return runtimeHandles{info: info, deleteFn: delFn, detachFn: detFn, reused: reused}
}

func attachLiveRuntime(ctx context.Context, cancelAll context.CancelFunc, cl *colab.Client, rt colab.Runtime, opts upOptions, progress io.Writer) (runtimeHandles, error) {
	gpu, shape := rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape
	if opts.OnStage != nil {
		opts.OnStage(4, fmt.Sprintf("Attaching to running %s (%s)...", opts.model, catalog.ChipDisplayName(gpu)))
	}
	fmt.Fprintf(progress, "  Reattaching to %s on running %s (%s)...\n", opts.model, catalog.ChipDisplayName(gpu), shape)
	subpath := false
	if pc, err := cl.FetchPortProxyToken(ctx, rt, 8000); err == nil && pc.URL != "" {
		rt.ConnectionInfo = pc
	} else if opts.useSubpathFallback {
		subpath = true
	}
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{RuntimeName: rt.Name, GPU: gpu, Model: opts.model, Port: opts.port, PID: os.Getpid(), CreatedAt: time.Now()})
	info := colab.ProxyInfo{
		Model: opts.model, RemoteModel: opts.model, GPU: gpu, Shape: shape,
		RuntimeName: rt.Name, UseSubpathProxy: subpath, StartedAt: time.Now(),
	}
	fillLiveCCU(ctx, cl, &info)
	info, err := colab.StartProxy(ctx, cl, rt, info, auth.DefaultDir(), opts.port, opts.idle, opts.ttl, cancelAll)
	if err != nil {
		return runtimeHandles{}, err
	}
	return makeRuntimeHandles(cl, cancelAll, info, true), nil
}

func preflightModel(ctx context.Context, client *http.Client, apiURL, modelID, hfToken string) (catalog.ModelFit, error) {
	repo := modelID
	if i := strings.Index(repo, ":"); i > 0 {
		repo = repo[:i]
	}
	fit, err := hf.FetchRepo(ctx, client, apiURL, repo, "", nil)
	if err != nil {
		return catalog.ModelFit{}, fmt.Errorf("check %s: %w", repo, err)
	}
	if fit.Model.Gated && strings.TrimSpace(hfToken) == "" {
		return catalog.ModelFit{}, fmt.Errorf("%s is gated on Hugging Face: accept its license at https://huggingface.co/%s and set HF_TOKEN", fit.Model.ID, fit.Model.ID)
	}
	return fit, nil
}

func fillLiveCCU(ctx context.Context, cl *colab.Client, info *colab.ProxyInfo) {
	if cl == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if ccu, err := cl.FetchCCUInfo(cctx); err == nil && ccu != nil {
		info.Balance, info.BurnRate = ccu.CurrentBalance, ccu.ConsumptionRateHourly
	}
}

func busySummaryErr(candidates []string, sawBusy bool, lastErr error) error {
	if !sawBusy {
		return lastErr
	}
	if len(candidates) == 1 {
		return fmt.Errorf("%w: %s is at capacity on Google Colab (pick another GPU or use -g auto)", errGPUBusy, catalog.ChipDisplayName(candidates[0]))
	}
	names := make([]string, len(candidates))
	for i, c := range candidates {
		names[i] = catalog.ChipDisplayName(c)
	}
	return fmt.Errorf("%w: all eligible GPUs (%s) are at capacity on Google Colab", errGPUBusy, strings.Join(names, ", "))
}

func logAttemptErr(progress io.Writer, onStage func(int, string), gpu, kind string, err error, hasNext bool) {
	reason := shortReason(err)
	if !hasNext {
		fmt.Fprintf(progress, "  %s %s (%s)\n", gpu, kind, reason)
		return
	}
	if onStage != nil {
		onStage(1, fmt.Sprintf("%s %s — trying next GPU...", gpu, kind))
	}
	fmt.Fprintf(progress, "  %s %s (%s) — trying next option...\n", gpu, kind, reason)
}

func shortReason(err error) string {
	s := strings.TrimSpace(err.Error())
	if strings.HasPrefix(s, "HTTP ") {
		if i := strings.Index(s, ": "); i >= 0 {
			s = strings.TrimSpace(s[i+2:])
		}
	}
	if len(s) > 140 {
		return s[:140] + "..."
	}
	return s
}
