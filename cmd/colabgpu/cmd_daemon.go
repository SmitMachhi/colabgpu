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
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
)

func cmdDaemon(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	vFlags := map[string]bool{"g": true, "gpu": true, "port": true, "idle": true, "oauth-config": true, "project": true}
	gpu := fs.String("g", "auto", "GPU mode or code (auto, rtx6000, H100, A100, L4, T4)")
	gpuLong := fs.String("gpu", "", "Alias for -g")
	port := fs.Int("port", 18100, "Fixed PQC HTTPS port")
	idle := fs.Duration("idle", 15*time.Minute, "Idle time before deleting GPU back to 0 CU/hr")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	piFlag := fs.Bool("pi", false, "Configure pi agent provider")
	jsonMode := fs.Bool("json", false, "Emit JSON startup record")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	model := "unsloth/Qwen3.8-27B-GGUF"
	if rest := fs.Args(); len(rest) > 0 && strings.TrimSpace(rest[0]) != "" {
		model = hf.NormalizeRepoInput(rest[0])
	}
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), *port); ok {
		return fmt.Errorf("port %d is already serving %s on %s (run \"colabgpu stop\" or pass --port)", *port, warm.Model, catalog.ChipDisplayName(warm.GPU))
	}
	opts := upOptions{model: model, gpuMode: firstNonEmpty(*gpuLong, *gpu), oauthPath: *oauthPath, project: *project, port: *port, idle: *idle, connectPi: *piFlag, jsonOut: *jsonMode}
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
		Wake: func(wctx context.Context, model string) (colab.WakeTarget, error) {
			return wakeLazyRuntime(wctx, opts, model, logOut)
		},
		Sleep:    sleepLazyRuntime,
		OnStatus: func(msg string) { fmt.Fprintf(logOut, "  [daemon] %s\n", msg) },
	}
	info, err := colab.StartLazyProxy(sessCtx, cfg, cancelAll)
	if err != nil {
		return err
	}
	piPath := ""
	if opts.connectPi {
		if piPath, err = piagent.Configure("", info); err != nil {
			cancelAll()
			return err
		}
		_, _ = piagent.PersistCATrust(info.CACertPath)
	}
	printDaemonReady(out, info, opts.idle, piPath, opts.jsonOut)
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
		wait := opts.wait || isAutoGPU(opts.gpuMode)
		if rt, gpu, shape, err = provisionWithWaitEvents(ctx, cl, opts.gpuMode, st, fit.Model.Q4Bytes, wait, 0, healthPath(), progress, nil, nil); err != nil {
			return colab.WakeTarget{}, exitError{code: 4, err: err}
		}
	}
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{RuntimeName: rt.Name, GPU: gpu, Model: model, Port: opts.port, PID: os.Getpid(), CreatedAt: time.Now()})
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

func printDaemonReady(w io.Writer, info colab.ProxyInfo, idle time.Duration, piPath string, asJSON bool) {
	if asJSON {
		out := map[string]any{"lazy": true, "proxy": info}
		if piPath != "" {
			out["pi_config"] = piPath
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	fmt.Fprintf(w, "\n  \x1b[1mcolabgpu\x1b[0m \x1b[2m· Listening\x1b[0m \x1b[1;32m(0 CU/hr until first prompt)\x1b[0m\n\n")
	fmt.Fprintf(w, "  \x1b[2mModel:\x1b[0m    %s\n  \x1b[2mBase URL:\x1b[0m \x1b[36m%s\x1b[0m\n  \x1b[2mAPI Key:\x1b[0m  %s\n  \x1b[2mCA Cert:\x1b[0m  \x1b[2m%s\x1b[0m\n  \x1b[2mIdle:     sleeps GPU after %s\x1b[0m\n",
		info.Model, info.BaseURL, info.APIKey, info.CACertPath, idle)
	printPiNotes(w, info, piPath)
	fmt.Fprint(w, "\n  \x1b[2mCtrl+C or `colabgpu stop` to exit\x1b[0m\n")
}
