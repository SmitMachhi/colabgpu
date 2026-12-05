// cmd_run.go executes unified `colabllm <repo> [prompt]` and `--serve` / batch JSONL commands.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/infer"
	"github.com/SmitMachhi/colabllm/internal/pqc"
)

func cmdDirect(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("colabllm", flag.ContinueOnError)
	vFlags := map[string]bool{"m": true, "model": true, "g": true, "gpu": true, "port": true, "j": true, "ttl": true, "idle": true, "runner": true, "oauth-config": true, "project": true}
	modelFlag := fs.String("m", "", "Hugging Face GGUF repo")
	gpu := fs.String("g", "auto", "GPU mode or code (auto, A100, G4, H100, L4, T4)")
	port := fs.Int("port", 18100, "Local PQC HTTPS port")
	jobs := fs.Int("j", 4, "Concurrent batch workers")
	ttl := fs.Duration("ttl", 30*time.Minute, "Max runtime TTL for --serve")
	idle := fs.Duration("idle", 15*time.Minute, "Idle timeout for --serve")
	runner := fs.String("runner", "llama", "Remote runner: llama, ollama, or vllm")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	serve := fs.Bool("serve", false, "Deploy PQC HTTPS API and stay running")
	oc := fs.Bool("opencode", false, "Configure OpenCode provider")
	jsonMode := fs.Bool("json", false, "JSON output / JSONL batch")
	dryRun := fs.Bool("dry-run", false, "Print resolved boot command")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	model, pos := strings.TrimSpace(*modelFlag), fs.Args()
	if model == "" && len(pos) > 0 {
		model, pos = hf.NormalizeRepoInput(pos[0]), pos[1:]
	}
	if *serve {
		return runUp(ctx, upOptions{model: model, gpuMode: *gpu, runner: *runner, oauthPath: *oauthPath, project: *project, port: *port, ttl: *ttl, idle: *idle, jsonOut: *jsonMode, dryRun: *dryRun, openCode: *oc}, out)
	}
	prompt := strings.TrimSpace(strings.Join(pos, " "))
	if *dryRun {
		return writeDryRun(model, *gpu, *runner, out)
	}
	return executeRun(ctx, runSpec{model, *gpu, *runner, *oauthPath, *project, prompt, *port, *jobs, *jsonMode}, in, out, errOut)
}

func cmdRun(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	vFlags := map[string]bool{"m": true, "model": true, "g": true, "gpu": true, "port": true, "j": true, "runner": true, "oauth-config": true, "project": true}
	mShort := fs.String("m", "", "Hugging Face GGUF repo")
	mLong := fs.String("model", "", "Alias for -m")
	gShort := fs.String("g", "auto", "GPU mode or live eligible code")
	gLong := fs.String("gpu", "", "Alias for -g")
	port := fs.Int("port", 18100, "Local PQC HTTPS port")
	jobs := fs.Int("j", 4, "Concurrent batch workers for JSONL stdin")
	runner := fs.String("runner", "llama", "Remote runner: llama, ollama, or vllm")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	jsonMode := fs.Bool("json", false, "JSON/JSONL batch mode from stdin")
	dryRun := fs.Bool("dry-run", false, "Print resolved command without provisioning GPU")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	model := firstNonEmpty(*mLong, *mShort)
	gpuMode := firstNonEmpty(*gLong, *gShort)
	promptArgs := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *dryRun {
		return writeDryRun(model, gpuMode, *runner, out)
	}
	return executeRun(ctx, runSpec{model, gpuMode, *runner, *oauthPath, *project, promptArgs, *port, *jobs, *jsonMode}, in, out, errOut)
}

func writeDryRun(model, gpuMode, runner string, out io.Writer) error {
	if strings.TrimSpace(model) == "" {
		return errors.New("usage: colabllm <hf-repo> --dry-run")
	}
	r, rModel, bootCmd := colab.BuildBootCommand(model, runner, 0)
	return json.NewEncoder(out).Encode(map[string]any{"dry_run": true, "model": model, "remote_model": rModel, "gpu_mode": gpuMode, "runner": r, "boot_cmd": bootCmd})
}

type runSpec struct {
	model, gpuMode, runner, oauthPath, project, promptArg string
	port, jobs                                            int
	jsonMode                                              bool
}

func executeRun(ctx context.Context, s runSpec, in io.Reader, out, errOut io.Writer) error {
	ep, cleanup, err := ensureRunEndpoint(ctx, s, errOut)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	var hc *http.Client
	if strings.HasPrefix(ep.LocalURL, "https://") {
		hc = pqc.ClientHTTP("127.0.0.1", ep.CACertPath, 15*time.Minute)
	}
	if s.jsonMode && s.promptArg == "" {
		avgTPS, err := infer.BatchJSONLAuth(ctx, hc, ep.LocalURL, ep.APIKey, ep.RemoteModel, s.jobs, in, out)
		catalog.SaveBench(benchPath(), ep.Model, ep.GPU, avgTPS)
		return err
	}
	prompt, err := readPromptInput(s.promptArg, in)
	if err != nil {
		return err
	}
	toks, dur, err := infer.ChatStreamAuth(ctx, hc, ep.LocalURL, ep.APIKey, ep.RemoteModel, prompt, out)
	if err == nil && toks > 0 && dur > 0 {
		catalog.SaveBench(benchPath(), ep.Model, ep.GPU, float64(toks)/dur.Seconds())
	}
	fmt.Fprintln(out)
	return err
}

func ensureRunEndpoint(ctx context.Context, s runSpec, errOut io.Writer) (colab.ProxyInfo, func(), error) {
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), s.port); ok {
		return warm, nil, nil
	}
	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	runCtx, cancelAll := context.WithCancel(runCtx)
	opts := upOptions{model: s.model, gpuMode: s.gpuMode, runner: s.runner, oauthPath: s.oauthPath, project: s.project, port: s.port, ttl: 2 * time.Hour}
	info, tear, err := bootManagedRuntime(runCtx, cancelAll, opts, errOut)
	if err != nil {
		stopSig()
		cancelAll()
		return colab.ProxyInfo{}, nil, err
	}
	return info, func() {
		tear()
		cancelAll()
		stopSig()
	}, nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func readPromptInput(argPrompt string, in io.Reader) (string, error) {
	var piped string
	if !isTTY(in) {
		raw, err := io.ReadAll(io.LimitReader(in, 4<<20))
		if err != nil {
			return "", err
		}
		piped = strings.TrimSpace(string(raw))
	}
	switch {
	case argPrompt != "" && piped != "":
		return argPrompt + "\n\n" + piped, nil
	case argPrompt != "":
		return argPrompt, nil
	case piped != "":
		return piped, nil
	default:
		return "", errors.New("usage: colabllm <hf-repo> \"prompt\" (or pipe stdin)")
	}
}
