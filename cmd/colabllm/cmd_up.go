// cmd_up.go keeps a GPU warm on 127.0.0.1 with lease journaling, fallback, and attach support.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

type upOptions struct {
	model, gpuMode, runner, oauthPath, project string
	port                                       int
	ttl, idle                                  time.Duration
	jsonOut, dryRun                            bool
}

func cmdUp(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	opts := upOptions{model: "qwen3-coder-30b"}
	vFlags := map[string]bool{"g": true, "gpu": true, "port": true, "ttl": true, "idle": true, "runner": true, "oauth-config": true, "project": true}
	gpu := fs.String("g", "auto", "GPU mode or code (cheap, smart, auto, T4, L4, A100, H100, G4)")
	gpuLong := fs.String("gpu", "", "Alias for -g")
	port := fs.Int("port", 18100, "Loopback proxy port")
	ttl := fs.Duration("ttl", 30*time.Minute, "Max runtime lifetime before auto-stop")
	idle := fs.Duration("idle", 15*time.Minute, "Idle timeout before auto-stop")
	runner := fs.String("runner", "ollama", "Remote runner: ollama, llama, or vllm")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	jsonOut := fs.Bool("json", false, "Print JSON status")
	dryRun := fs.Bool("dry-run", false, "Print boot plan without creating runtime")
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
	opts.oauthPath, opts.project, opts.jsonOut, opts.dryRun = *oauthPath, *project, *jsonOut, *dryRun
	return runUp(ctx, opts, out)
}

func runUp(ctx context.Context, opts upOptions, out io.Writer) error {
	if opts.dryRun {
		runner, rModel, bootCmd := colab.BuildBootCommand(opts.model, opts.runner, 0)
		plan := map[string]any{"dry_run": true, "model": opts.model, "gpu_mode": opts.gpuMode, "runner": runner, "remote_model": rModel, "boot_cmd": bootCmd, "port": opts.port}
		if opts.jsonOut {
			return json.NewEncoder(out).Encode(plan)
		}
		fmt.Fprintf(out, "[DRY RUN] model=%s gpu_mode=%s runner=%s port=127.0.0.1:%d\n%s\n", opts.model, opts.gpuMode, runner, opts.port, bootCmd)
		return nil
	}
	if warm, ok := colab.ProbeLocalProxy(ctx, opts.port); ok {
		if opts.jsonOut {
			return json.NewEncoder(out).Encode(warm)
		}
		fmt.Fprintf(out, "Attached to warm GPU %s (%s) at %s\n", warm.GPU, warm.Model, warm.LocalURL)
		return nil
	}
	sessCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	sessCtx, cancelAll := context.WithCancel(sessCtx)
	defer cancelAll()

	info, cleanup, err := bootManagedRuntime(sessCtx, cancelAll, opts, io.Discard)
	if err != nil {
		return err
	}
	defer cleanup()
	if opts.jsonOut {
		_ = json.NewEncoder(out).Encode(info)
	} else {
		fmt.Fprintf(out, "READY %s on %s at %s (Ctrl+C or `colabllm stop` to free GPU)\n", info.Model, info.GPU, info.LocalURL)
	}
	<-sessCtx.Done()
	return nil
}

func startAndChat(ctx context.Context, modelID, gpuCode string, port int, in io.Reader, out io.Writer) error {
	sessCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	sessCtx, cancelAll := context.WithCancel(sessCtx)
	defer cancelAll()

	opts := upOptions{model: modelID, gpuMode: gpuCode, runner: "ollama", port: port, ttl: 2 * time.Hour, idle: 30 * time.Minute}
	info, cleanup, err := bootManagedRuntime(sessCtx, cancelAll, opts, out)
	if err != nil {
		return err
	}
	defer cleanup()
	return tui.ChatLoop(sessCtx, nil, info.LocalURL, info.RemoteModel, in, out)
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
	rt, pickedGPU, err := provisionWithFallback(ctx, cl, opts.model, opts.gpuMode, st.EligibleGPUs)
	if err != nil {
		return colab.ProxyInfo{}, nil, exitError{code: 4, err: err}
	}
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{RuntimeName: rt.Name, GPU: pickedGPU, Model: opts.model, Port: opts.port, CreatedAt: time.Now()})
	cleanup := func() {
		cctx, c := context.WithTimeout(context.Background(), 15*time.Second)
		defer c()
		_ = cl.DeleteRuntime(cctx, rt.Name)
		_ = colab.RemoveLease(colab.DefaultJournalPath(), rt.Name)
	}
	runner, rModel, bootCmd := colab.BuildBootCommand(opts.model, opts.runner, 0)
	fmt.Fprintf(progress, "  Booting %s (%s) on %s...\n", opts.model, runner, pickedGPU)
	if err := colab.Bootstrap(ctx, rt.ConnectionInfo, bootCmd, colab.BootConfig{HTTP: cfg.HTTPClient}); err != nil {
		cleanup()
		return colab.ProxyInfo{}, nil, err
	}
	info := colab.ProxyInfo{Model: opts.model, RemoteModel: rModel, GPU: pickedGPU, RuntimeName: rt.Name, StartedAt: time.Now()}
	addr, err := colab.StartProxy(ctx, cl, rt, info, opts.port, opts.idle, opts.ttl, cancelAll)
	if err != nil {
		cleanup()
		return colab.ProxyInfo{}, nil, err
	}
	info.LocalURL = "http://" + addr
	return info, cleanup, nil
}

func provisionWithFallback(ctx context.Context, cl *colab.Client, modelID, gpuMode string, eligible []string) (colab.Runtime, string, error) {
	minVRAM := 16
	if m, ok := catalog.LookupModel(modelID); ok {
		minVRAM = m.MinVRAMGB
	}
	primary, err := catalog.RouteGPU(gpuMode, eligible, minVRAM)
	if err != nil {
		return colab.Runtime{}, "", err
	}
	candidates := []string{primary}
	if strings.EqualFold(gpuMode, "auto") || strings.EqualFold(gpuMode, "cheap") || strings.EqualFold(gpuMode, "smart") {
		for _, g := range eligible {
			if g != primary {
				if spec, ok := catalog.LookupGPU(g); ok && spec.VRAMGB >= minVRAM {
					candidates = append(candidates, g)
				}
			}
		}
	}
	var lastErr error
	for _, g := range candidates {
		if rt, err := cl.CreateRuntime(ctx, g); err == nil {
			return rt, g, nil
		} else {
			lastErr = err
		}
	}
	return colab.Runtime{}, "", lastErr
}
