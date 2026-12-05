// cmd_up.go boots Colab runtimes with PQC HTTPS local gateway, High-RAM fallback, and OpenCode wiring.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

type upOptions struct {
	model, gpuMode, runner, oauthPath, project string
	port                                       int
	ttl, idle                                  time.Duration
	jsonOut, dryRun, openCode                  bool
}

func cmdUp(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	opts := upOptions{}
	vFlags := map[string]bool{"g": true, "gpu": true, "port": true, "ttl": true, "idle": true, "runner": true, "oauth-config": true, "project": true}
	gpu := fs.String("g", "auto", "GPU mode or live eligible code (auto, G4, H100, A100, L4, T4)")
	gpuLong := fs.String("gpu", "", "Alias for -g")
	port := fs.Int("port", 18100, "Loopback PQC HTTPS port")
	ttl := fs.Duration("ttl", 30*time.Minute, "Max runtime lifetime before auto-stop")
	idle := fs.Duration("idle", 15*time.Minute, "Idle timeout before auto-stop")
	runner := fs.String("runner", "llama", "Remote runner: llama, ollama, or vllm")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	jsonOut := fs.Bool("json", false, "Print JSON status")
	dryRun := fs.Bool("dry-run", false, "Print boot plan without creating runtime")
	oc := fs.Bool("opencode", false, "Write colabllm PQC provider into OpenCode config")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		opts.model = fs.Arg(0)
	}
	opts.gpuMode = *gpu
	if strings.TrimSpace(*gpuLong) != "" {
		opts.gpuMode = *gpuLong
	}
	opts.port, opts.ttl, opts.idle, opts.runner = *port, *ttl, *idle, *runner
	opts.oauthPath, opts.project, opts.jsonOut, opts.dryRun, opts.openCode = *oauthPath, *project, *jsonOut, *dryRun, *oc
	return runUp(ctx, opts, out)
}

func runUp(ctx context.Context, opts upOptions, out io.Writer) error {
	if opts.dryRun {
		if strings.TrimSpace(opts.model) == "" {
			return errors.New("usage: colabllm up <hf-repo> --dry-run")
		}
		runner, rModel, bootCmd := colab.BuildBootCommand(opts.model, opts.runner, 0)
		plan := map[string]any{"dry_run": true, "model": opts.model, "gpu_mode": opts.gpuMode, "runner": runner, "remote_model": rModel, "boot_cmd": bootCmd, "port": opts.port}
		if opts.jsonOut {
			return json.NewEncoder(out).Encode(plan)
		}
		fmt.Fprintf(out, "[DRY RUN] model=%s gpu_mode=%s runner=%s port=https://127.0.0.1:%d\n%s\n", opts.model, opts.gpuMode, runner, opts.port, bootCmd)
		return nil
	}
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), opts.port); ok {
		return printServeReady(out, warm, opts.jsonOut, opts.openCode)
	}
	sessCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	sessCtx, cancelAll := context.WithCancel(sessCtx)
	defer cancelAll()

	progress := out
	if opts.jsonOut {
		progress = os.Stderr
	}
	info, cleanup, err := bootManagedRuntime(sessCtx, cancelAll, opts, progress)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := printServeReady(out, info, opts.jsonOut, opts.openCode); err != nil {
		return err
	}
	<-sessCtx.Done()
	return nil
}

func bootManagedRuntime(ctx context.Context, cancelAll context.CancelFunc, opts upOptions, progress io.Writer) (colab.ProxyInfo, func(), error) {
	cfg := authConfig(opts.oauthPath, opts.project, 2*time.Minute)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return colab.ProxyInfo{}, nil, mapAuthErr(err)
	}
	cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	_, _ = colab.ReapStale(ctx, cl, colab.DefaultJournalPath())

	st, err := cl.FetchAccountStatus(ctx)
	if err != nil {
		return colab.ProxyInfo{}, nil, err
	}
	if st.Tier == "FREE" {
		return colab.ProxyInfo{}, nil, exitError{code: 3, err: errors.New("paid Google AI Pro / Colab Pro subscription required")}
	}
	if strings.TrimSpace(opts.model) == "" {
		opts.model, err = resolveTopHFModel(ctx, cfg.HTTPClient, st.EligibleGPUs)
		if err != nil {
			return colab.ProxyInfo{}, nil, err
		}
	}
	rt, pickedGPU, pickedShape, err := provisionWithFallback(ctx, cl, opts.gpuMode, st, progress)
	if err != nil {
		return colab.ProxyInfo{}, nil, exitError{code: 4, err: err}
	}
	return finalizeManagedRuntime(ctx, cancelAll, cl, rt, opts, pickedGPU, pickedShape, cfg.HTTPClient, progress)
}

func finalizeManagedRuntime(ctx context.Context, cancelAll context.CancelFunc, cl *colab.Client, rt colab.Runtime, opts upOptions, gpu, shape string, httpClient *http.Client, progress io.Writer) (colab.ProxyInfo, func(), error) {
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{RuntimeName: rt.Name, GPU: gpu, Model: opts.model, Port: opts.port, CreatedAt: time.Now()})
	cleanup := func() {
		cctx, c := context.WithTimeout(context.Background(), 15*time.Second)
		defer c()
		_ = cl.DeleteRuntime(cctx, rt.Name)
		_ = colab.RemoveLease(colab.DefaultJournalPath(), rt.Name)
	}
	runner, rModel, bootCmd := colab.BuildBootCommand(opts.model, opts.runner, 0)
	fmt.Fprintf(progress, "  Deploying %s (%s) on %s (%s)...\n", opts.model, runner, gpu, shape)
	subpath, err := colab.Bootstrap(ctx, rt.ConnectionInfo, bootCmd, colab.BootConfig{HTTP: httpClient, Progress: progress})
	if err != nil {
		cleanup()
		return colab.ProxyInfo{}, nil, err
	}
	info := colab.ProxyInfo{
		Model: opts.model, RemoteModel: rModel, GPU: gpu, Shape: shape,
		RuntimeName: rt.Name, UseSubpathProxy: subpath, StartedAt: time.Now(),
	}
	info, err = colab.StartProxy(ctx, cl, rt, info, auth.DefaultDir(), opts.port, opts.idle, opts.ttl, cancelAll)
	if err != nil {
		cleanup()
		return colab.ProxyInfo{}, nil, err
	}
	return info, cleanup, nil
}

func provisionWithFallback(ctx context.Context, cl *colab.Client, gpuMode string, st colab.AccountStatus, progress io.Writer) (colab.Runtime, string, string, error) {
	primary, err := catalog.RouteGPU(gpuMode, st.EligibleGPUs)
	if err != nil {
		return colab.Runtime{}, "", "", err
	}
	candidates := []string{primary}
	if strings.TrimSpace(gpuMode) == "" || strings.EqualFold(gpuMode, "auto") {
		for _, g := range st.EligibleGPUs {
			if g != primary {
				candidates = append(candidates, g)
			}
		}
	}
	var lastErr error
	for _, g := range candidates {
		for _, sh := range colab.ShapesForGPU(st.Specs, g) {
			fmt.Fprintf(progress, "  Requesting %s (%s)...\n", g, sh)
			if rt, err := cl.CreateRuntime(ctx, g, sh); err == nil {
				return rt, g, sh, nil
			} else {
				lastErr = err
				if strings.Contains(err.Error(), "resource_exhausted") {
					fmt.Fprintf(progress, "  %s busy on Colab — trying next option...\n", g)
				}
			}
		}
	}
	return colab.Runtime{}, "", "", lastErr
}
