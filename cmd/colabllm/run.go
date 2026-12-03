// run.go implements `colabllm run` and `colabllm stop` via Google's official Colab REST API.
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

func runModel(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	gpu := fs.String("gpu", "", "Override Colab GPU code (T4, L4, A100, H100, G4)")
	port := fs.Int("port", 18100, "Local loopback proxy port")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	dryRun := fs.Bool("dry-run", false, "Print resolved GPU, runner, and API plan only")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	ordered := reorderFlags(args, map[string]bool{"gpu": true, "port": true, "oauth-config": true, "project": true})
	if err := fs.Parse(ordered); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: colabllm run <model> [--gpu G4] [--port 18100] [--dry-run]")
	}
	plan, err := colab.BuildLaunchPlan(fs.Arg(0), *gpu, *port)
	if err != nil {
		return err
	}
	color := ui.UseColor(out, *plain)
	if *dryRun {
		ui.RenderRunPlan(out, plan.ModelID, plan.GPU, plan.Runner, plan.LocalPort, plan.Steps, true, color)
		return nil
	}
	cfg := authCfg(*oauthPath, *project, 2*time.Minute)
	return launchLive(ctx, cfg, out, errOut, plan, nil, strings.TrimSpace(*gpu) != "", *plain, color)
}

func launchLive(ctx context.Context, cfg auth.Config, out, errOut io.Writer, plan colab.LaunchPlan, eligible []string, forcedGPU, plain, color bool) error {
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		if errors.Is(err, auth.ErrNotAuthenticated) {
			ui.RenderAuthHint(errOut, ui.UseColor(errOut, plain))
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
	if len(eligible) == 0 && !forcedGPU {
		eligible = st.EligibleGPUs
	}

	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	rt, finalPlan, err := createRuntimeWithFallback(runCtx, client, plan, eligible, forcedGPU)
	if err != nil {
		return err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = client.DeleteRuntime(stopCtx, rt.Name)
	}()

	ui.RenderRunPlan(out, finalPlan.ModelID, finalPlan.GPU, finalPlan.Runner, finalPlan.LocalPort, finalPlan.Steps, false, color)
	_, addr, err := colab.StartLocalProxy(runCtx, rt.ConnectionInfo, finalPlan.LocalPort)
	if err != nil {
		return err
	}
	printReadyInfo(out, finalPlan, rt, addr)
	<-runCtx.Done()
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
	fmt.Fprintf(out, "  Local proxy: http://%s  (Press Ctrl+C to stop runtime)\n\n", addr)
	if _, lines, err := tools.Snippet(plan.ModelID, "claude", "", plan.LocalPort); err == nil {
		for _, line := range lines {
			fmt.Fprintln(out, "  "+line)
		}
		fmt.Fprintln(out)
	}
}

func runStop(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	rtName := fs.String("runtime", "", "Specific runtime resource name to delete")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := authCfg(*oauthPath, *project, 15*time.Second)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		if errors.Is(err, auth.ErrNotAuthenticated) {
			ui.RenderAuthHint(errOut, ui.UseColor(errOut, *plain))
			return errAuthHandled
		}
		return err
	}
	client := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	if strings.TrimSpace(*rtName) != "" {
		if err := client.DeleteRuntime(ctx, *rtName); err != nil {
			return err
		}
		fmt.Fprintf(out, "Deleted runtime %q.\n", *rtName)
		return nil
	}
	runtimes, err := client.ListRuntimes(ctx)
	if err != nil {
		return err
	}
	for _, rt := range runtimes {
		if err := client.DeleteRuntime(ctx, rt.Name); err != nil {
			return err
		}
		fmt.Fprintf(out, "Deleted runtime %q.\n", rt.Name)
	}
	if len(runtimes) == 0 {
		fmt.Fprintln(out, "No active Colab runtimes.")
	}
	return nil
}
