// cmd_run.go executes unified `colabgpu <repo> [prompt]` and `--serve` / batch JSONL commands.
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
	"github.com/SmitMachhi/colabgpu/internal/infer"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func cmdDirect(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("colabgpu", flag.ContinueOnError)
	vFlags := map[string]bool{"m": true, "g": true, "gpu": true, "port": true, "ctx": true, "j": true, "ttl": true, "idle": true, "oauth-config": true, "project": true}
	modelFlag := fs.String("m", "", "Hugging Face GGUF repo")
	gpu := fs.String("g", "auto", "GPU mode or code (auto, rtx6000, H100, A100, L4, T4)")
	gpuLong := fs.String("gpu", "", "Alias for -g")
	port := fs.Int("port", 18100, "Local PQC HTTPS port")
	ctxLen := fs.Int("ctx", 0, "Context window tokens (0 = auto, recommended)")
	jobs := fs.Int("j", 4, "Concurrent batch workers")
	ttl := fs.Duration("ttl", 30*time.Minute, "Max runtime TTL for --serve")
	idle := fs.Duration("idle", 15*time.Minute, "Idle timeout for --serve")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	serve := fs.Bool("serve", false, "Deploy PQC HTTPS API and stay running")
	keep := fs.Bool("keep", false, "Keep Colab GPU warm after exiting")
	wait := fs.Bool("wait", false, "Retry every 30s when Colab GPUs are at capacity")
	piFlag := fs.Bool("pi", false, "Configure pi agent provider")
	claudeFlag := fs.Bool("claude", false, "Launch Claude Code connected to local endpoint")
	codexFlag := fs.Bool("codex", false, "Launch Codex connected to local endpoint")
	jsonMode := fs.Bool("json", false, "JSON output / JSONL batch")
	dryRun := fs.Bool("dry-run", false, "Print resolved boot plan")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	gpuMode := firstNonEmpty(*gpuLong, *gpu)
	model, pos := strings.TrimSpace(*modelFlag), fs.Args()
	if model == "" && len(pos) > 0 {
		model, pos = hf.NormalizeRepoInput(pos[0]), pos[1:]
	}
	agentKind := resolveFlagAgent(*claudeFlag, *codexFlag)
	if (*piFlag || agentKind != "") && *ctxLen == 0 {
		*ctxLen = 65536
	}
	if *serve || agentKind != "" {
		if model == "" {
			return errors.New("usage: colabgpu <hf-repo> --serve")
		}
		return runServe(ctx, upOptions{model: model, gpuMode: gpuMode, oauthPath: *oauthPath, project: *project, connectPi: *piFlag, launchAgent: agentKind, port: *port, ctxLen: *ctxLen, ttl: *ttl, idle: *idle, jsonOut: *jsonMode, dryRun: *dryRun, keepWarm: *keep, wait: *wait}, out)
	}
	prompt := strings.TrimSpace(strings.Join(pos, " "))
	if *dryRun {
		return writeDryRun(model, gpuMode, *port, *jsonMode, out)
	}
	return executeRun(ctx, runSpec{model, gpuMode, *oauthPath, *project, prompt, *port, *jobs, *ctxLen, *jsonMode, *keep, *wait}, in, out, errOut)
}

func writeDryRun(model, gpuMode string, port int, asJSON bool, out io.Writer) error {
	if strings.TrimSpace(model) == "" {
		return errors.New("usage: colabgpu <hf-repo> --dry-run")
	}
	rModel, bootCmd := colab.BuildBootCommand(model, "", 0)
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]any{"dry_run": true, "model": model, "remote_model": rModel, "gpu_mode": gpuMode, "runner": "llama.cpp", "port": port, "boot_cmd": bootCmd})
	}
	fmt.Fprintf(out, "[DRY RUN] model=%s\n  GPU: %s\n  Endpoint: https://127.0.0.1:%d/v1 (TLS 1.3 X25519MLKEM768)\n  Runner: llama.cpp (131072 ctx)\n", model, gpuMode, port)
	return nil
}

type runSpec struct {
	model, gpuMode, oauthPath, project, promptArg string
	port, jobs, ctxLen                            int
	jsonMode, keepWarm, wait                      bool
}

func executeRun(ctx context.Context, s runSpec, in io.Reader, out, errOut io.Writer) error {
	var batch []infer.BatchIn
	var prompt string
	var err error
	if s.jsonMode && s.promptArg == "" {
		if batch, err = infer.ReadBatchInputs(in); err != nil {
			return err
		}
		if len(batch) == 0 {
			return errors.New("usage: colabgpu <hf-repo> --json < tasks.jsonl")
		}
	} else if prompt, err = readPromptInput(s.promptArg, in); err != nil {
		return err
	}

	ep, cleanup, err := ensureRunEndpoint(ctx, s, errOut)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	hc := pqc.ClientHTTP("127.0.0.1", ep.CACertPath, 15*time.Minute)
	if len(batch) > 0 {
		avgTPS := infer.RunBatchInputs(ctx, hc, ep.LocalURL, ep.APIKey, ep.RemoteModel, s.jobs, batch, out)
		catalog.SaveBench(benchPath(), ep.Model, ep.GPU, avgTPS)
		return nil
	}
	st, err := infer.ChatStreamStats(ctx, hc, ep.LocalURL, ep.APIKey, ep.RemoteModel, prompt, out, false)
	if err == nil && st.TPS > 0 {
		catalog.SaveBench(benchPath(), ep.Model, ep.GPU, st.TPS)
		if !s.jsonMode {
			fmt.Fprintln(errOut, "\n"+tui.FormatTPSMeter(st))
		}
	}
	fmt.Fprintln(out)
	return err
}

func ensureRunEndpoint(ctx context.Context, s runSpec, errOut io.Writer) (colab.ProxyInfo, func(), error) {
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), s.port); ok {
		if !warmMatches(warm, s.model, s.gpuMode) {
			return colab.ProxyInfo{}, nil, fmt.Errorf("port %d is already serving %s on %s (run \"colabgpu stop\" or pass --port)", s.port, warm.Model, catalog.ChipDisplayName(warm.GPU))
		}
		return warm, nil, nil
	}
	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	runCtx, cancelAll := context.WithCancel(runCtx)
	opts := upOptions{model: s.model, gpuMode: s.gpuMode, oauthPath: s.oauthPath, project: s.project, port: s.port, ctxLen: s.ctxLen, ttl: 2 * time.Hour, keepWarm: s.keepWarm, wait: s.wait}
	h, err := bootManagedRuntime(runCtx, cancelAll, opts, errOut)
	if err != nil {
		stopSig()
		cancelAll()
		return colab.ProxyInfo{}, nil, err
	}
	tear := h.deleteFn
	if opts.keepWarm || h.reused {
		tear = h.detachFn
	}
	return h.info, func() {
		tear()
		cancelAll()
		stopSig()
	}, nil
}

func resolveFlagAgent(claude, codex bool) AgentKind {
	switch {
	case claude:
		return AgentClaude
	case codex:
		return AgentCodex
	default:
		return ""
	}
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
		return "", errors.New("usage: colabgpu <hf-repo> \"prompt\" (or pipe stdin)")
	}
}
