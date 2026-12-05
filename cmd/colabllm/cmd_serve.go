// cmd_serve.go renders PQC endpoint output and runs the interactive Screen 2 / chat lifecycle.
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

	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/opencode"
	"github.com/SmitMachhi/colabllm/internal/pqc"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

func printServeReady(w io.Writer, info colab.ProxyInfo, asJSON, withOC bool) error {
	ocPath := ""
	if withOC {
		ocPath, _ = opencode.Configure("", info)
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

	opts := upOptions{model: modelID, gpuMode: gpuCode, runner: "llama", port: port, ttl: 2 * time.Hour, idle: 30 * time.Minute}
	info, cleanup, err := bootManagedRuntime(sessCtx, cancelAll, opts, out)
	if err != nil {
		return err
	}
	defer cleanup()

	f, ok := in.(*os.File)
	if ok {
		if !tui.WaitDeployedAction(f, out, info, opencode.CAEnvCommand(info.CACertPath), func() string { return onOC(info) }) {
			return nil
		}
	}
	c := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 15*time.Minute)
	return tui.ChatLoop(sessCtx, c, info.LocalURL, info.APIKey, info.RemoteModel, in, out)
}
