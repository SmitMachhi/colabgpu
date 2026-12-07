// cmd_serve.go runs `--serve` mode, renders PQC endpoint output, and hosts Step 3 / chat loop.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func runServe(ctx context.Context, opts upOptions, out io.Writer) error {
	if opts.dryRun {
		return writeDryRun(opts.model, opts.gpuMode, opts.port, opts.jsonOut, out)
	}
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), opts.port); ok {
		if !warmMatches(warm, opts.model, opts.gpuMode) {
			return fmt.Errorf("port %d is already serving %s on %s (run \"colabgpu stop\" or pass --port)", opts.port, warm.Model, warm.GPU)
		}
		return printServeReady(out, warm, opts.jsonOut, opts.connectPi)
	}
	sessCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	sessCtx, cancelAll := context.WithCancel(sessCtx)
	defer cancelAll()

	progress := out
	if opts.jsonOut {
		progress = os.Stderr
	}
	h, err := bootManagedRuntime(sessCtx, cancelAll, opts, progress)
	if err != nil {
		return err
	}
	if err := printServeReady(out, h.info, opts.jsonOut, opts.connectPi); err != nil {
		if opts.keepWarm || h.reused {
			h.detachFn()
		} else {
			h.deleteFn()
		}
		return err
	}
	<-sessCtx.Done()
	if opts.keepWarm || h.reused {
		h.detachFn()
		fmt.Fprintf(progress, "\n  Kept %s warm with %s on Colab.\n  Resume: colabgpu  |  Stop: colabgpu stop\n", h.info.GPU, h.info.Model)
	} else {
		h.deleteFn()
	}
	return nil
}

func printServeReady(w io.Writer, info colab.ProxyInfo, asJSON, connectPi bool) error {
	piPath := ""
	if connectPi {
		if info.ContextSize == 0 && info.LocalURL != "" && info.CACertPath != "" {
			c := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 5*time.Second)
			info.ContextSize = piagent.ProbeContextSize(context.Background(), c, info.LocalURL, info.APIKey)
		}
		var err error
		if piPath, err = piagent.Configure("", info); err != nil {
			return err
		}
	}
	if asJSON {
		return json.NewEncoder(w).Encode(info)
	}
	fmt.Fprintf(w, "\n  READY %s on %s (%s)\n  Base URL: %s\n  API Key:  %s\n  CA Cert:  %s\n  TLS:      TLS 1.3 · %s\n",
		info.Model, info.GPU, info.Shape, info.BaseURL, info.APIKey, info.CACertPath, info.PQCGroup)
	if cost := tui.FormatCostLine(info.Balance, info.BurnRate); cost != "" {
		fmt.Fprintf(w, "  Cost:     %s\n", cost)
	}
	printPiNotes(w, info, piPath)
	fmt.Fprintln(w, "  (Ctrl+C or `colabgpu stop` to free GPU)")
	return nil
}

func printPiNotes(w io.Writer, info colab.ProxyInfo, piPath string) {
	if piPath == "" {
		return
	}
	fmt.Fprintf(w, "  pi:       %s\n", piPath)
	_, trustNote := piagent.PersistCATrust(info.CACertPath)
	line := "  Trust CA: " + piagent.CAEnvCommand(info.CACertPath)
	if trustNote != "" {
		line += " (" + trustNote + ")"
	}
	fmt.Fprintln(w, line)
	fmt.Fprintf(w, "  Run:      pi --provider colabgpu --model %s\n", piagent.BaseModelID(info.Model))
	if !piagent.HasPi() {
		fmt.Fprintf(w, "  Install pi: %s\n", piagent.InstallCommand())
	}
}
