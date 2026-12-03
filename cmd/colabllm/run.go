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
	"syscall"
	"time"

	"github.com/SmitMachhi/colabllm/internal/colab"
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
	return launchLive(ctx, out, errOut, plan, *plain, color)
}

func launchLive(ctx context.Context, out, errOut io.Writer, plan colab.LaunchPlan, plain, color bool) error {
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

	ui.RenderRunPlan(out, plan.ModelID, plan.GPU, plan.Session, plan.Runner, plan.LocalPort, plan.Steps, false, color)
	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	if err := c.NewSession(runCtx, plan.Session, plan.GPU); err != nil {
		return err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = c.StopSession(stopCtx, plan.Session)
	}()

	remoteBG := fmt.Sprintf("nohup %s >/tmp/colabllm.log 2>&1 &", plan.RemoteCmd)
	if _, err := c.ExecSSH(runCtx, plan.Session, remoteBG); err != nil {
		return err
	}
	tunnel := exec.CommandContext(runCtx, "ssh", c.TunnelArgs(plan.Session, plan.LocalPort, plan.RemotePort)...)
	tunnel.Stderr = errOut
	fmt.Fprintf(out, "  Serving at http://127.0.0.1:%d  (Press Ctrl+C to stop the GPU)\n\n", plan.LocalPort)
	return tunnel.Run()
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
