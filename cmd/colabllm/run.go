// run.go implements `colabllm run` via Google's official Colab REST API.
package main

import (
	"context"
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
	"github.com/SmitMachhi/colabllm/internal/tools"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

type launchOpts struct {
	tool                string
	skipBoot, forcedGPU bool
	plain, color        bool
	in                  io.Reader
}

func runModel(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	gpu := fs.String("gpu", "", "Override Colab GPU code (T4, L4, A100, H100, G4)")
	port := fs.Int("port", 18100, "Local loopback proxy port")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	tool := fs.String("tool", "", "Auto-launch coding tool (claude, codex, opencode)")
	claude := fs.Bool("claude", false, "Auto-launch Claude Code once model is ready")
	codex := fs.Bool("codex", false, "Auto-launch Codex once model is ready")
	opencode := fs.Bool("opencode", false, "Auto-launch OpenCode once model is ready")
	noBoot := fs.Bool("no-boot", false, "Skip remote Jupyter runner auto-boot")
	dryRun := fs.Bool("dry-run", false, "Print resolved GPU, runner, and API plan only")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	vFlags := map[string]bool{"gpu": true, "port": true, "oauth-config": true, "project": true, "tool": true}
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: colabllm run <model> [--gpu G4] [--claude] [--dry-run]")
	}
	toolName, err := tools.ResolveToolFlag(*tool, *claude, *codex, *opencode)
	if err != nil {
		return err
	}
	plan, err := colab.BuildLaunchPlan(fs.Arg(0), *gpu, *port)
	if err != nil {
		return err
	}
	color := ui.UseColor(out, *plain)
	if *dryRun {
		printDryPlan(out, plan, toolName, color)
		return nil
	}
	cfg := authCfg(*oauthPath, *project, 2*time.Minute)
	opts := launchOpts{tool: toolName, skipBoot: *noBoot, forcedGPU: strings.TrimSpace(*gpu) != "", plain: *plain, color: color, in: in}
	return launchLive(ctx, cfg, out, errOut, plan, nil, opts)
}

func printDryPlan(out io.Writer, plan colab.LaunchPlan, toolName string, color bool) {
	ui.RenderRunPlan(out, plan.ModelID, plan.GPU, plan.Runner, plan.LocalPort, plan.Steps, true, color)
	if toolName != "" {
		if title, lines, err := tools.Snippet(plan.ModelID, toolName, "", plan.LocalPort); err == nil {
			ui.RenderSnippet(out, plan.ModelID, title, lines, color)
		}
	}
}

func launchLive(ctx context.Context, cfg auth.Config, out, errOut io.Writer, plan colab.LaunchPlan, eligible []string, opts launchOpts) error {
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		if errors.Is(err, auth.ErrNotAuthenticated) {
			ui.RenderAuthHint(errOut, ui.UseColor(errOut, opts.plain))
			return errAuthHandled
		}
		return err
	}
	client := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	st, err := client.FetchAccountStatus(ctx)
	if err != nil {
		return err
	}
	if st.Tier == "FREE" {
		return errors.New("paid Google AI Pro / Colab Pro subscription required for remote runtimes")
	}
	if len(eligible) == 0 && !opts.forcedGPU {
		eligible = st.EligibleGPUs
	}
	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	rt, finalPlan, err := createRuntimeWithFallback(runCtx, client, plan, eligible, opts.forcedGPU)
	if err != nil {
		return err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = client.DeleteRuntime(stopCtx, rt.Name)
	}()
	return bootProxyAndRunTool(runCtx, cfg, out, errOut, finalPlan, rt, opts)
}

func bootProxyAndRunTool(ctx context.Context, cfg auth.Config, out, errOut io.Writer, plan colab.LaunchPlan, rt colab.Runtime, opts launchOpts) error {
	ui.RenderRunPlan(out, plan.ModelID, plan.GPU, plan.Runner, plan.LocalPort, plan.Steps, false, opts.color)
	_, addr, err := colab.StartLocalProxy(ctx, rt.ConnectionInfo, plan.LocalPort)
	if err != nil {
		return err
	}
	if !opts.skipBoot {
		fmt.Fprintf(out, "  Booting %s on %s via Colab runtime...\n", plan.Runner, plan.GPU)
		bcfg := colab.BootstrapConfig{HTTP: cfg.HTTPClient, RemotePort: plan.RemotePort}
		if err := colab.BootstrapModel(ctx, rt.ConnectionInfo, plan.RemoteCmd, bcfg); err != nil {
			return err
		}
	}
	printReadyInfo(out, plan, rt, addr)
	if opts.tool != "" {
		return tools.LaunchTool(ctx, plan.ModelID, opts.tool, plan.LocalPort, opts.in, out, errOut)
	}
	<-ctx.Done()
	return nil
}

func createRuntimeWithFallback(ctx context.Context, client *colab.Client, plan colab.LaunchPlan, eligible []string, forcedGPU bool) (colab.Runtime, colab.LaunchPlan, error) {
	if forcedGPU || len(eligible) == 0 {
		rt, err := client.CreateRuntime(ctx, plan.GPU)
		return rt, plan, err
	}
	minVRAM := 0
	if spec, ok := catalog.LookupModel(plan.ModelID); ok {
		minVRAM = spec.MinVRAMGB
	}
	var lastErr error
	for _, gpu := range colab.FallbackGPUs(plan.GPU, eligible, minVRAM) {
		rt, err := client.CreateRuntime(ctx, gpu)
		if err == nil {
			if gpu != plan.GPU {
				plan, _ = colab.BuildLaunchPlan(plan.ModelID, gpu, plan.LocalPort)
			}
			return rt, plan, nil
		}
		lastErr = err
	}
	return colab.Runtime{}, plan, lastErr
}

func printReadyInfo(out io.Writer, plan colab.LaunchPlan, rt colab.Runtime, addr string) {
	fmt.Fprintf(out, "  Runtime: %s\n", rt.Name)
	fmt.Fprintf(out, "  READY at http://%s  (Press Ctrl+C to stop runtime)\n\n", addr)
	if _, lines, err := tools.Snippet(plan.ModelID, "claude", "", plan.LocalPort); err == nil {
		for _, line := range lines {
			fmt.Fprintln(out, "  "+line)
		}
		fmt.Fprintln(out)
	}
}
