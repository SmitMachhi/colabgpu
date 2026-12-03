// run.go implements `colabllm run` and `colabllm stop` via Google's official `colab` CLI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/tools"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

func runModel(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	gpu := fs.String("gpu", "", "Override Colab GPU code (T4, L4, A100, H100, G4)")
	port := fs.Int("port", 18100, "Local loopback port for forwarding")
	session := fs.String("session", "colabllm", "Colab session name")
	dryRun := fs.Bool("dry-run", false, "Print resolved GPU, runner, and launch commands only")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	ordered := reorderFlags(args, map[string]bool{"gpu": true, "port": true, "session": true})
	if err := fs.Parse(ordered); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: colabllm run <model> [--gpu G4] [--port 18100] [--dry-run]")
	}
	plan, err := colab.BuildLaunchPlan(fs.Arg(0), *gpu, *session, *port)
	if err != nil {
		return err
	}
	color := ui.UseColor(out, *plain)
	if *dryRun {
		ui.RenderRunPlan(out, plan.ModelID, plan.GPU, plan.Session, plan.Runner, plan.LocalPort, plan.Steps, true, color)
		return nil
	}
	return launchLive(ctx, out, errOut, plan, nil, strings.TrimSpace(*gpu) != "", *plain, color)
}

func launchLive(ctx context.Context, out, errOut io.Writer, plan colab.LaunchPlan, eligible []string, forcedGPU, plain, color bool) error {
	c, err := colab.NewClient()
	if err != nil {
		if errors.Is(err, colab.ErrCLINotFound) {
			ui.RenderColabSetup(errOut, runtime.GOOS == "windows", ui.UseColor(errOut, plain))
			return errAuthHandled
		}
		return err
	}
	st, err := c.FetchUsage(ctx)
	if err != nil {
		if errors.Is(err, colab.ErrNotSignedIn) {
			ui.RenderAuthHint(errOut, ui.UseColor(errOut, plain))
			return errAuthHandled
		}
		return err
	}
	if st.Balance <= 0 {
		return errors.New("paid Colab Compute Units required for remote SSH sessions (free tier disallows remote servers)")
	}
	if len(eligible) == 0 && !forcedGPU {
		eligible, _ = c.DiscoverGPUs(ctx, st, colab.DefaultGPUCachePath(), false)
	}

	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	plan, err = startSessionWithFallback(runCtx, c, plan, eligible, forcedGPU)
	if err != nil {
		return err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = c.StopSession(stopCtx, plan.Session)
	}()

	ui.RenderRunPlan(out, plan.ModelID, plan.GPU, plan.Session, plan.Runner, plan.LocalPort, plan.Steps, false, color)
	if _, err := c.ExecSSH(runCtx, plan.Session, fmt.Sprintf("nohup %s >/tmp/colabllm.log 2>&1 &", plan.RemoteCmd)); err != nil {
		return err
	}
	tunnel := exec.CommandContext(runCtx, "ssh", c.TunnelArgs(plan.Session, plan.LocalPort, plan.RemotePort)...)
	tunnel.Stderr = errOut
	printReadyHint(out, plan)
	return tunnel.Run()
}

func startSessionWithFallback(ctx context.Context, c *colab.Client, plan colab.LaunchPlan, eligible []string, forcedGPU bool) (colab.LaunchPlan, error) {
	if forcedGPU || len(eligible) == 0 {
		return plan, c.NewSession(ctx, plan.Session, plan.GPU)
	}
	minVRAM := 0
	if spec, ok := catalog.LookupModel(plan.ModelID); ok {
		minVRAM = spec.MinVRAMGB
	}
	var lastErr error
	for _, gpu := range colab.FallbackGPUs(plan.GPU, eligible, minVRAM) {
		if err := c.NewSession(ctx, plan.Session, gpu); err == nil {
			if gpu == plan.GPU {
				return plan, nil
			}
			updated, _ := colab.BuildLaunchPlan(plan.ModelID, gpu, plan.Session, plan.LocalPort)
			return updated, nil
		} else {
			lastErr = err
		}
	}
	return plan, lastErr
}

func printReadyHint(out io.Writer, plan colab.LaunchPlan) {
	fmt.Fprintf(out, "  Serving at http://127.0.0.1:%d  (Press Ctrl+C to stop the GPU)\n\n", plan.LocalPort)
	if _, lines, err := tools.Snippet(plan.ModelID, "claude", "", plan.LocalPort); err == nil {
		for _, line := range lines {
			fmt.Fprintln(out, "  "+line)
		}
		fmt.Fprintln(out)
	}
}

func runStop(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	session := fs.String("session", "colabllm", "Colab session name")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := colab.NewClient()
	if err != nil {
		if errors.Is(err, colab.ErrCLINotFound) {
			ui.RenderColabSetup(errOut, runtime.GOOS == "windows", ui.UseColor(errOut, *plain))
			return errAuthHandled
		}
		return err
	}
	if err := c.StopSession(ctx, *session); err != nil {
		return err
	}
	fmt.Fprintf(out, "Stopped Colab session %q.\n", *session)
	return nil
}
