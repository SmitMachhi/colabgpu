// cmd_boot.go provisions eligible Colab GPUs and attaches the local PQC HTTPS gateway.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
)

type upOptions struct {
	model, gpuMode, runtimeName, oauthPath, project string
	port, ctxLen                                    int
	ttl, idle                                       time.Duration
	jsonOut, dryRun, connectPi, keepWarm, wait      bool
	useSubpathFallback                              bool
	launchAgent                                     AgentKind
	artifact                                        *hf.ArtifactInfo
	OnEvent                                         func(colab.BootEvent)
	OnStage                                         func(stage int, note string)
	OnProvision                                     func(ProvisionEvent)
}

var errGPUBusy = errors.New("GPU busy on Google Colab")

func warmMatches(warm colab.ProxyInfo, wantModel, wantGPU string) bool {
	m := strings.TrimSpace(wantModel)
	return (m == "" || strings.EqualFold(warm.Model, m)) && gpuAllowed(warm.GPU, wantGPU)
}

func bootManagedRuntime(ctx context.Context, cancelAll context.CancelFunc, opts upOptions, progress io.Writer) (runtimeHandles, error) {
	cfg := authConfig(opts.oauthPath, opts.project, 2*time.Minute)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return runtimeHandles{}, mapAuthErr(err)
	}
	cl := newColabClient(cfg, creds)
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
	if opts.ctxLen != 0 && (opts.ctxLen < 8192 || opts.ctxLen > 524288) {
		return runtimeHandles{}, fmt.Errorf("context %d out of bounds [8192, 524288]", opts.ctxLen)
	}
	if rt, ready, found := findReusableRuntime(ctx, cl, st.ActiveRuntimes, opts.model, opts.gpuMode, opts.runtimeName); found {
		if ready {
			return attachLiveRuntime(ctx, cancelAll, cl, rt, opts, progress)
		}
		if _, err := resolveAndValidateBoot(ctx, cfg.HTTPClient, &opts, rt.RuntimeSpec.Accelerator, st.EligibleGPUs); err != nil {
			return runtimeHandles{}, err
		}
		return finalizeManagedRuntime(ctx, cancelAll, cl, rt, opts, rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape, cfg.HTTPClient, progress, true)
	}
	if name := strings.TrimSpace(opts.runtimeName); name != "" {
		return runtimeHandles{}, fmt.Errorf("runtime %q is not active (expired or deleted; omit --runtime to provision a new GPU)", name)
	}
	if opts.OnStage != nil {
		opts.OnStage(0, "Checking Hugging Face model...")
	}
	fit, err := resolveAndValidateBoot(ctx, cfg.HTTPClient, &opts, "", st.EligibleGPUs)
	if err != nil {
		return runtimeHandles{}, err
	}
	wait := opts.wait || isAutoGPU(opts.gpuMode)
	rt, pickedGPU, pickedShape, err := provisionWithWaitEvents(ctx, cl, opts.gpuMode, st, fit.Model.Q4Bytes, wait, 0, healthPath(), progress, opts.OnStage, opts.OnProvision)
	if err != nil {
		return runtimeHandles{}, exitError{code: 4, err: err}
	}
	return finalizeManagedRuntime(ctx, cancelAll, cl, rt, opts, pickedGPU, pickedShape, cfg.HTTPClient, progress, false)
}

func finalizeManagedRuntime(ctx context.Context, cancelAll context.CancelFunc, cl *colab.Client, rt colab.Runtime, opts upOptions, gpu, shape string, httpClient *http.Client, progress io.Writer, reused bool) (runtimeHandles, error) {
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{RuntimeName: rt.Name, GPU: gpu, Model: opts.model, Port: opts.port, PID: os.Getpid(), CreatedAt: time.Now()})
	rModel, bootCmd, plan, err := buildBootForOptions(opts, gpu)
	if err != nil {
		cleanupFailedRuntime(cl, rt.Name, reused)
		return runtimeHandles{}, err
	}
	portConn, _ := cl.FetchPortProxyToken(ctx, rt, 8000)
	if opts.OnStage != nil {
		opts.OnStage(2, fmt.Sprintf("Launching on %s (%s)...", catalog.ChipDisplayName(gpu), shape))
	}
	fmt.Fprintf(progress, "  Deploying %s (%s) on %s (%s)...\n", opts.model, plan.Engine, catalog.ChipDisplayName(gpu), shape)
	subpath, err := colab.Bootstrap(ctx, rt.ConnectionInfo, bootCmd, colab.BootConfig{HTTP: httpClient, PortConn: portConn, WantModel: rModel, Progress: progress, OnEvent: opts.OnEvent})
	if err != nil {
		cleanupFailedRuntime(cl, rt.Name, reused)
		return runtimeHandles{}, err
	}
	if !subpath && portConn.URL != "" {
		rt.ConnectionInfo = portConn
	}
	info := colab.ProxyInfo{
		Model: opts.model, RemoteModel: rModel, Engine: plan.Engine, GPU: gpu, Shape: shape,
		Parallel: plan.Parallel, Vision: plan.Vision, RuntimeName: rt.Name, UseSubpathProxy: subpath, StartedAt: time.Now(),
	}
	fillLiveCCU(ctx, cl, &info)
	if opts.OnStage != nil {
		opts.OnStage(4, "Starting local PQC TLS 1.3 gateway...")
	}
	info, err = colab.StartProxy(ctx, cl, rt, info, auth.DefaultDir(), opts.port, opts.idle, opts.ttl, cancelAll)
	if err != nil {
		cleanupFailedRuntime(cl, rt.Name, reused)
		return runtimeHandles{}, err
	}
	return makeRuntimeHandles(cl, cancelAll, info, reused), nil
}

func cleanupFailedRuntime(cl *colab.Client, rtName string, reused bool) {
	if reused {
		return
	}
	cctx, c := context.WithTimeout(context.Background(), 15*time.Second)
	_ = cl.DeleteRuntime(cctx, rtName)
	c()
	_ = colab.RemoveLease(colab.DefaultJournalPath(), rtName)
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

func isAutoGPU(mode string) bool {
	m := strings.TrimSpace(mode)
	return m == "" || strings.EqualFold(m, "auto")
}

func healthPath() string {
	if dir := auth.DefaultDir(); strings.TrimSpace(dir) != "" {
		return filepath.Join(dir, "gpu_health.json")
	}
	return ""
}
