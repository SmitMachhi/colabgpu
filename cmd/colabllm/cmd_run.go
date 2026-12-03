// cmd_run.go executes ffmpeg-style single prompts or concurrent JSONL batches on Colab GPUs.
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

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/infer"
)

func cmdRun(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	vFlags := map[string]bool{"m": true, "model": true, "g": true, "gpu": true, "port": true, "j": true, "runner": true, "oauth-config": true, "project": true}
	mShort := fs.String("m", "", "Hugging Face GGUF repo (default: top live download)")
	mLong := fs.String("model", "", "Alias for -m")
	gShort := fs.String("g", "auto", "GPU mode or live eligible code (auto, G4, H100, A100, L4, T4)")
	gLong := fs.String("gpu", "", "Alias for -g")
	port := fs.Int("port", 18100, "Local proxy port")
	jobs := fs.Int("j", 4, "Concurrent batch workers for JSONL stdin")
	runner := fs.String("runner", "ollama", "Remote runner: ollama, llama, or vllm")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	jsonMode := fs.Bool("json", false, "JSON/JSONL batch mode from stdin")
	dryRun := fs.Bool("dry-run", false, "Print resolved command without provisioning GPU")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	model := *mShort
	if strings.TrimSpace(*mLong) != "" {
		model = *mLong
	}
	gpuMode := *gShort
	if strings.TrimSpace(*gLong) != "" {
		gpuMode = *gLong
	}
	promptArgs := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *dryRun {
		if strings.TrimSpace(model) == "" {
			return errors.New("usage: colabllm run -m <hf-repo> --dry-run")
		}
		r, rModel, bootCmd := colab.BuildBootCommand(model, *runner, 0)
		return json.NewEncoder(out).Encode(map[string]any{"dry_run": true, "model": model, "remote_model": rModel, "gpu_mode": gpuMode, "runner": r, "boot_cmd": bootCmd})
	}
	return executeRun(ctx, runSpec{model, gpuMode, *runner, *oauthPath, *project, promptArgs, *port, *jobs, *jsonMode}, in, out, errOut)
}

type runSpec struct {
	model, gpuMode, runner, oauthPath, project, promptArg string
	port, jobs                                            int
	jsonMode                                              bool
}

func executeRun(ctx context.Context, s runSpec, in io.Reader, out, errOut io.Writer) error {
	baseURL, remoteModel, modelID, gpu, cleanup, err := ensureRunEndpoint(ctx, s, errOut)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	if s.jsonMode && s.promptArg == "" {
		avgTPS, err := infer.BatchJSONL(ctx, nil, baseURL, remoteModel, s.jobs, in, out)
		catalog.SaveBench(benchPath(), modelID, gpu, avgTPS)
		return err
	}
	prompt, err := readPromptInput(s.promptArg, in)
	if err != nil {
		return err
	}
	toks, dur, err := infer.ChatStream(ctx, nil, baseURL, remoteModel, prompt, out)
	if err == nil && toks > 0 && dur > 0 {
		catalog.SaveBench(benchPath(), modelID, gpu, float64(toks)/dur.Seconds())
	}
	fmt.Fprintln(out)
	return err
}

func ensureRunEndpoint(ctx context.Context, s runSpec, errOut io.Writer) (baseURL, remoteModel, modelID, gpu string, cleanup func(), err error) {
	if warm, ok := colab.ProbeLocalProxy(ctx, s.port); ok {
		return warm.LocalURL, warm.RemoteModel, warm.Model, warm.GPU, nil, nil
	}
	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	runCtx, cancelAll := context.WithCancel(runCtx)
	opts := upOptions{model: s.model, gpuMode: s.gpuMode, runner: s.runner, oauthPath: s.oauthPath, project: s.project, port: s.port, ttl: 2 * time.Hour}
	info, tear, err := bootManagedRuntime(runCtx, cancelAll, opts, errOut)
	if err != nil {
		stopSig()
		cancelAll()
		return "", "", "", "", nil, err
	}
	cleanup = func() {
		tear()
		cancelAll()
		stopSig()
	}
	return info.LocalURL, info.RemoteModel, info.Model, info.GPU, cleanup, nil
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
		return "", errors.New("usage: colabllm run \"prompt\" (or pipe stdin)")
	}
}
