// cmd_boot.go provisions eligible Colab GPUs and attaches the local PQC HTTPS gateway.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
)

type upOptions struct {
	model, gpuMode, runtimeName, oauthPath, project, connect string
	port                                                     int
	ttl, idle                                       time.Duration
	jsonOut, dryRun, openCode, keepWarm, wait bool
	useSubpathFallback                     bool
	OnEvent                                         func(colab.BootEvent)
	OnStage                                         func(stage int, note string)
}

var errGPUBusy = errors.New("GPU busy on Google Colab")

func warmMatches(warm colab.ProxyInfo, wantModel, wantGPU string) bool {
	if m := strings.TrimSpace(wantModel); m != "" && !strings.EqualFold(warm.Model, m) {
		return false
	}
	if g := strings.TrimSpace(wantGPU); g != "" && !strings.EqualFold(g, "auto") && !strings.EqualFold(warm.GPU, g) {
		return false
	}
	return true
}

func bootManagedRuntime(ctx context.Context, cancelAll context.CancelFunc, opts upOptions, progress io.Writer) (runtimeHandles, error) {
	cfg := authConfig(opts.oauthPath, opts.project, 2*time.Minute)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return runtimeHandles{}, mapAuthErr(err)
	}
	cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	_, _ = colab.ReapStale(ctx, cl, colab.DefaultJournalPath())

	st, err := cl.FetchAccountStatus(ctx)
	if err != nil {
		return runtimeHandles{}, err
	}
	if st.Tier == "FREE" {
		return runtimeHandles{}, exitError{code: 3, err: errors.New("paid Google AI Pro / Colab Pro subscription required")}
	}
	if strings.TrimSpace(opts.model) == "" {
		return runtimeHandles{}, errors.New("model repo required")
	}
	if rt, ready, found := findReusableRuntime(ctx, cl, st.ActiveRuntimes, opts.model, opts.gpuMode, opts.runtimeName); found {
		if ready {
			return attachLiveRuntime(ctx, cancelAll, cl, rt, opts, progress)
		}
		if _, err := preflightModel(ctx, cfg.HTTPClient, hf.DefaultAPIURL, opts.model, hf.ResolveToken()); err != nil {
			return runtimeHandles{}, err
		}
		return finalizeManagedRuntime(ctx, cancelAll, cl, rt, opts, rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape, cfg.HTTPClient, progress, true)
	}
	if opts.OnStage != nil {
		opts.OnStage(0, "Checking Hugging Face model...")
	}
	fit, err := preflightModel(ctx, cfg.HTTPClient, hf.DefaultAPIURL, opts.model, hf.ResolveToken())
	if err != nil {
		return runtimeHandles{}, err
	}
	rt, pickedGPU, pickedShape, err := provisionWithWait(ctx, cl, opts.gpuMode, st, fit.Model.Q4Bytes, opts.wait, 30*time.Second, progress, opts.OnStage)
	if err != nil {
		return runtimeHandles{}, exitError{code: 4, err: err}
	}
	return finalizeManagedRuntime(ctx, cancelAll, cl, rt, opts, pickedGPU, pickedShape, cfg.HTTPClient, progress, false)
}

func finalizeManagedRuntime(ctx context.Context, cancelAll context.CancelFunc, cl *colab.Client, rt colab.Runtime, opts upOptions, gpu, shape string, httpClient *http.Client, progress io.Writer, reused bool) (runtimeHandles, error) {
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{RuntimeName: rt.Name, GPU: gpu, Model: opts.model, Port: opts.port, CreatedAt: time.Now()})
	rModel, bootCmd := colab.BuildBootCommand(opts.model, hf.ResolveToken(), 0)
	portConn, _ := cl.FetchPortProxyToken(ctx, rt, 8000)
	if opts.OnStage != nil {
		opts.OnStage(2, fmt.Sprintf("Launching on %s (%s)...", gpu, shape))
	}
	fmt.Fprintf(progress, "  Deploying %s (llama.cpp) on %s (%s)...\n", opts.model, gpu, shape)
	subpath, err := colab.Bootstrap(ctx, rt.ConnectionInfo, bootCmd, colab.BootConfig{HTTP: httpClient, PortConn: portConn, WantModel: rModel, Progress: progress, OnEvent: opts.OnEvent})
	if err != nil {
		if !reused {
			cctx, c := context.WithTimeout(context.Background(), 15*time.Second)
			_ = cl.DeleteRuntime(cctx, rt.Name)
			c()
			_ = colab.RemoveLease(colab.DefaultJournalPath(), rt.Name)
		}
		return runtimeHandles{}, err
	}
	if !subpath && portConn.URL != "" {
		rt.ConnectionInfo = portConn
	}
	info := colab.ProxyInfo{
		Model: opts.model, RemoteModel: rModel, GPU: gpu, Shape: shape,
		RuntimeName: rt.Name, UseSubpathProxy: subpath, StartedAt: time.Now(),
	}
	fillLiveCCU(ctx, cl, &info)
	if opts.OnStage != nil {
		opts.OnStage(4, "Starting local PQC TLS 1.3 gateway...")
	}
	info, err = colab.StartProxy(ctx, cl, rt, info, auth.DefaultDir(), opts.port, opts.idle, opts.ttl, cancelAll)
	if err != nil {
		return runtimeHandles{}, err
	}
	return makeRuntimeHandles(cl, cancelAll, info, reused), nil
}

type gpuAttempt struct{ gpu, shape string }

func buildAttempts(gpuMode string, st colab.AccountStatus, needBytes int64) ([]gpuAttempt, []string, error) {
	primary, err := catalog.RouteGPU(gpuMode, st.EligibleGPUs)
	if err != nil {
		return nil, nil, err
	}
	candidates := []string{primary}
	if strings.TrimSpace(gpuMode) == "" || strings.EqualFold(gpuMode, "auto") {
		candidates = filterAutoGPUs(catalog.OrderGPUsForModel(st.EligibleGPUs, needBytes), needBytes)
	}
	var out []gpuAttempt
	for _, g := range candidates {
		for _, sh := range colab.ShapesForGPU(st.Specs, g) {
			out = append(out, gpuAttempt{g, sh})
		}
	}
	return out, candidates, nil
}

func provisionWithFallback(ctx context.Context, cl *colab.Client, gpuMode string, st colab.AccountStatus, needBytes int64, progress io.Writer, onStage func(int, string)) (colab.Runtime, string, string, error) {
	attempts, candidates, err := buildAttempts(gpuMode, st, needBytes)
	if err != nil {
		return colab.Runtime{}, "", "", err
	}
	var lastErr error
	sawBusy := false
	for i, a := range attempts {
		if onStage != nil {
			onStage(1, fmt.Sprintf("Requesting %s (%s)...", a.gpu, a.shape))
		}
		fmt.Fprintf(progress, "  Requesting %s (%s)...\n", a.gpu, a.shape)
		if rt, err := cl.CreateRuntime(ctx, a.gpu, a.shape); err == nil {
			return rt, a.gpu, a.shape, nil
		} else {
			lastErr = err
			if isCapacityErr(err) {
				sawBusy = true
				logAttemptErr(progress, onStage, a.gpu, "busy", err, i+1 < len(attempts))
			} else if i+1 < len(attempts) {
				logAttemptErr(progress, onStage, a.gpu, "failed", err, true)
			}
		}
	}
	if sawBusy {
		if len(candidates) == 1 {
			return colab.Runtime{}, "", "", fmt.Errorf("%w: %s is at capacity on Google Colab (pick another GPU or use -g auto)", errGPUBusy, candidates[0])
		}
		return colab.Runtime{}, "", "", fmt.Errorf("%w: all eligible GPUs (%s) are at capacity on Google Colab", errGPUBusy, strings.Join(candidates, ", "))
	}
	return colab.Runtime{}, "", "", lastErr
}

func isCapacityErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "quota") || strings.Contains(s, "rate limit") || strings.Contains(s, "too many") {
		return false
	}
	return strings.Contains(s, "resource_exhausted") || strings.Contains(s, "capacity") || strings.Contains(s, "unavailable")
}

func filterAutoGPUs(ordered []string, needBytes int64) []string {
	var fits, offload []string
	for _, g := range ordered {
		v := float64(catalog.ChipVRAMGB(g)) * 1e9
		if needBytes <= 1 || v <= 0 || float64(needBytes) <= v*0.85 {
			fits = append(fits, g)
		} else if float64(needBytes) <= v*1.6 {
			offload = append(offload, g)
		}
	}
	for _, s := range [][]string{fits, offload, ordered[:min(1, len(ordered))]} {
		if len(s) > 0 {
			return s
		}
	}
	return ordered
}
