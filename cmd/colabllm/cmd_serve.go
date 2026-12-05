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

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/opencode"
	"github.com/SmitMachhi/colabllm/internal/pqc"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

func runServe(ctx context.Context, opts upOptions, out io.Writer) error {
	if opts.dryRun {
		return writeDryRun(opts.model, opts.gpuMode, opts.port, opts.jsonOut, out)
	}
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), opts.port); ok {
		if !warmMatches(warm, opts.model, opts.gpuMode) {
			return fmt.Errorf("port %d is already serving %s on %s (run \"colabllm stop\" or pass --port)", opts.port, warm.Model, warm.GPU)
		}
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

func printServeReady(w io.Writer, info colab.ProxyInfo, asJSON, withOC bool) error {
	ocPath := ""
	if withOC {
		var err error
		if ocPath, err = opencode.Configure("", info); err != nil {
			return err
		}
	}
	if asJSON {
		return json.NewEncoder(w).Encode(info)
	}
	fmt.Fprintf(w, "\n  READY %s on %s (%s)\n  Base URL: %s\n  API Key:  %s\n  CA Cert:  %s\n  TLS:      TLS 1.3 · %s\n",
		info.Model, info.GPU, info.Shape, info.BaseURL, info.APIKey, info.CACertPath, info.PQCGroup)
	if ocPath != "" {
		fmt.Fprintf(w, "  OpenCode: %s (%s)\n", ocPath, opencode.CAEnvCommand(info.CACertPath))
	}
	fmt.Fprintln(w, "  (Ctrl+C or `colabllm stop` to free GPU)")
	return nil
}

func startInteractiveSession(ctx context.Context, modelID, gpuCode string, port int, in io.Reader, out io.Writer, onOC func(colab.ProxyInfo) string) error {
	sessCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	sessCtx, cancelAll := context.WithCancel(sessCtx)
	defer cancelAll()

	opts := upOptions{model: modelID, gpuMode: gpuCode, port: port, ttl: 2 * time.Hour, idle: 30 * time.Minute}
	info, cleanup, err := bootManagedRuntime(sessCtx, cancelAll, opts, out)
	if err != nil {
		return err
	}
	defer cleanup()

	c := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 15*time.Minute)
	f, isFile := in.(*os.File)
	for {
		if isFile && !tui.WaitDeployedAction(f, out, info, opencode.CAEnvCommand(info.CACertPath), func() string { return onOC(info) }) {
			return nil
		}
		if err := tui.ChatLoop(sessCtx, c, info.LocalURL, info.APIKey, info.RemoteModel, in, out); err != nil {
			return err
		}
		if !isFile || sessCtx.Err() != nil {
			return nil
		}
	}
}
