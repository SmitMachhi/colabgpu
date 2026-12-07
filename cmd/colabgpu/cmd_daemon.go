// cmd_daemon.go runs the always-on lazy-wake PQC proxy sleeping at 0 CU until first prompt.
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

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/harness"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/opencode"
)

func cmdDaemon(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	vFlags := map[string]bool{"g": true, "gpu": true, "port": true, "idle": true, "oauth-config": true, "project": true, "connect": true}
	gpu := fs.String("g", "auto", "GPU mode or code (auto, A100, G4, H100, L4, T4)")
	gpuLong := fs.String("gpu", "", "Alias for -g")
	port := fs.Int("port", 18100, "Fixed PQC HTTPS port")
	idle := fs.Duration("idle", 15*time.Minute, "Idle time before deleting GPU back to 0 CU/hr")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	connect := fs.String("connect", "", "Tools to configure: pi, opencode, codex, cursor, claude, detected, all")
	piFlag := fs.Bool("pi", false, "Configure pi agent provider")
	oc := fs.Bool("opencode", false, "Configure OpenCode provider")
	jsonMode := fs.Bool("json", false, "Emit JSON startup record")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	model := "unsloth/Qwen3.8-27B-GGUF"
	if rest := fs.Args(); len(rest) > 0 && strings.TrimSpace(rest[0]) != "" {
		model = hf.NormalizeRepoInput(rest[0])
	}
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), *port); ok {
		return fmt.Errorf("port %d is already serving %s on %s (run \"colabgpu stop\" or pass --port)", *port, warm.Model, warm.GPU)
	}
	opts := upOptions{model: model, gpuMode: firstNonEmpty(*gpuLong, *gpu), oauthPath: *oauthPath, project: *project, port: *port, idle: *idle, connect: resolveConnectFlag(*connect, *piFlag, *oc), jsonOut: *jsonMode}
	return runLazyDaemon(ctx, opts, out)
}

func runLazyDaemon(ctx context.Context, opts upOptions, out io.Writer) error {
	sessCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	sessCtx, cancelAll := context.WithCancel(sessCtx)
	defer cancelAll()

	logOut := out
	if opts.jsonOut {
		logOut = os.Stderr
	}
	cfg := colab.LazyConfig{
		StateDir: auth.DefaultDir(), Port: opts.port, DefaultModel: opts.model, Idle: opts.idle,
		Wake:     func(wctx context.Context, model string) (colab.WakeTarget, error) { return wakeLazyRuntime(wctx, opts, model, logOut) },
		Sleep:    sleepLazyRuntime,
		OnStatus: func(msg string) { fmt.Fprintf(logOut, "  [daemon] %s\n", msg) },
	}
	info, err := colab.StartLazyProxy(sessCtx, cfg, cancelAll)
	if err != nil {
		return err
	}
	var results []harness.Result
	if opts.connect != "" {
		if results, err = harness.Configure(opts.connect, info); err != nil {
			cancelAll()
			return err
		}
	}
	printDaemonReady(out, info, opts.idle, results, opts.jsonOut)
	<-sessCtx.Done()
	return nil
}

func wakeLazyRuntime(ctx context.Context, opts upOptions, model string, progress io.Writer) (colab.WakeTarget, error) {
	cfg := authConfig(opts.oauthPath, opts.project, 2*time.Minute)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return colab.WakeTarget{}, mapAuthErr(err)
	}
	cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	_, _ = colab.ReapStale(ctx, cl, colab.DefaultJournalPath())
	st, err := cl.FetchAccountStatus(ctx)
	if err != nil {
		return colab.WakeTarget{}, err
	}
	if st.Tier == "FREE" {
		return colab.WakeTarget{}, exitError{code: 3, err: errors.New("paid Google AI Pro / Colab Pro subscription required")}
	}
	rt, ready, found := findReusableRuntime(ctx, cl, st.ActiveRuntimes, model, opts.gpuMode, opts.runtimeName)
	if found && ready {
		return buildWakeTarget(ctx, cl, rt, model, rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape, false)
	}
	fit, err := preflightModel(ctx, cfg.HTTPClient, hf.DefaultAPIURL, model, hf.ResolveToken())
	if err != nil {
		return colab.WakeTarget{}, err
	}
	gpu, shape, reused := rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape, found
	if !found {
		if rt, gpu, shape, err = provisionWithFallback(ctx, cl, opts.gpuMode, st, fit.Model.Q4Bytes, progress, nil); err != nil {
			return colab.WakeTarget{}, exitError{code: 4, err: err}
		}
	}
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{RuntimeName: rt.Name, GPU: gpu, Model: model, Port: opts.port, CreatedAt: time.Now()})
	rModel, bootCmd := colab.BuildBootCommand(model, hf.ResolveToken(), 0)
	portConn, _ := cl.FetchPortProxyToken(ctx, rt, 8000)
	subpath, err := colab.Bootstrap(ctx, rt.ConnectionInfo, bootCmd, colab.BootConfig{HTTP: cfg.HTTPClient, PortConn: portConn, WantModel: rModel, Progress: progress})
	if err != nil {
		if !reused {
			cctx, c := context.WithTimeout(context.Background(), 15*time.Second)
			_ = cl.DeleteRuntime(cctx, rt.Name)
			c()
			_ = colab.RemoveLease(colab.DefaultJournalPath(), rt.Name)
		}
		return colab.WakeTarget{}, err
	}
	if !subpath && portConn.URL != "" {
		rt.ConnectionInfo = portConn
	}
	return buildWakeTarget(ctx, cl, rt, model, gpu, shape, subpath)
}

func buildWakeTarget(ctx context.Context, cl *colab.Client, rt colab.Runtime, model, gpu, shape string, subpath bool) (colab.WakeTarget, error) {
	info := colab.ProxyInfo{
		Model: model, RemoteModel: model, GPU: gpu, Shape: shape,
		RuntimeName: rt.Name, UseSubpathProxy: subpath, StartedAt: time.Now(),
	}
	fillLiveCCU(ctx, cl, &info)
	return colab.WakeTarget{Info: info, Conn: rt.ConnectionInfo, Client: cl}, nil
}

func sleepLazyRuntime(wt colab.WakeTarget) {
	if wt.Client == nil || wt.Info.RuntimeName == "" {
		return
	}
	cctx, c := context.WithTimeout(context.Background(), 15*time.Second)
	defer c()
	_ = wt.Client.DeleteRuntime(cctx, wt.Info.RuntimeName)
	_ = colab.RemoveLease(colab.DefaultJournalPath(), wt.Info.RuntimeName)
}

func printDaemonReady(w io.Writer, info colab.ProxyInfo, idle time.Duration, harnesses []harness.Result, asJSON bool) {
	if asJSON {
		_ = json.NewEncoder(w).Encode(map[string]any{"lazy": true, "proxy": info, "harnesses": harnesses})
		return
	}
	fmt.Fprintf(w, "\n  colabgpu · Listening \x1b[2m(0 CU/hr until first prompt)\x1b[0m\n\n")
	fmt.Fprintf(w, "  Model:    %s\n  Base URL: %s\n  API Key:  %s\n  CA Cert:  %s\n  Idle:     sleeps GPU after %s\n",
		info.Model, info.BaseURL, info.APIKey, info.CACertPath, idle)
	for _, r := range harnesses {
		fmt.Fprintf(w, "  %-9s %s\n", r.Tool+":", r.Path)
	}
	if len(harnesses) > 0 {
		fmt.Fprintf(w, "  Trust CA: %s\n", opencode.CAEnvCommand(info.CACertPath))
	}
	fmt.Fprint(w, "\n  \x1b[2mCtrl+C or `colabgpu stop` to exit\x1b[0m\n")
}
