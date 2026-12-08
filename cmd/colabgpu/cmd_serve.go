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
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
	"github.com/SmitMachhi/colabgpu/internal/tui"
	"net/http"
	"strings"
)

func runServe(ctx context.Context, opts upOptions, out io.Writer) error {
	if opts.dryRun {
		return writeDryRun(opts.model, opts.gpuMode, opts.port, opts.jsonOut, out)
	}
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), opts.port); ok {
		if !warmMatches(warm, opts.model, opts.gpuMode) {
			return fmt.Errorf("port %d is already serving %s on %s (run \"colabgpu stop\" or pass --port)", opts.port, warm.Model, catalog.ChipDisplayName(warm.GPU))
		}
		if opts.launchAgent != "" {
			return launchAgentChild(opts.launchAgent, warm, os.Stdin, out, os.Stderr)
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
	if opts.launchAgent != "" {
		err = launchAgentChild(opts.launchAgent, h.info, os.Stdin, out, os.Stderr)
	} else if err = printServeReady(out, h.info, opts.jsonOut, opts.connectPi); err == nil {
		<-sessCtx.Done()
	}
	if err != nil {
		if opts.keepWarm || h.reused {
			h.detachFn()
		} else {
			h.deleteFn()
		}
		return err
	}
	if opts.keepWarm || h.reused {
		h.detachFn()
		fmt.Fprintf(progress, "\n  Kept %s warm with %s on Colab.\n  Resume: colabgpu  |  Stop: colabgpu stop\n", catalog.ChipDisplayName(h.info.GPU), h.info.Model)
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
	fmt.Fprintf(w, "\n  \x1b[1;32mREADY %s\x1b[0m \x1b[2mon %s (%s)\x1b[0m\n  \x1b[2mBase URL:\x1b[0m \x1b[36m%s\x1b[0m\n  \x1b[2mAPI Key:\x1b[0m  %s\n  \x1b[2mCA Cert:\x1b[0m  \x1b[2m%s\x1b[0m\n  \x1b[2mTLS:\x1b[0m      \x1b[36mTLS 1.3 · %s\x1b[0m\n",
		info.Model, catalog.ChipDisplayName(info.GPU), info.Shape, info.BaseURL, info.APIKey, info.CACertPath, info.PQCGroup)
	if cost := tui.FormatCostLine(info.Balance, info.BurnRate); cost != "" {
		fmt.Fprintf(w, "  \x1b[2mCost:\x1b[0m     %s\n", cost)
	}
	printPiNotes(w, info, piPath)
	fmt.Fprintln(w, "  \x1b[2m(Ctrl+C or `colabgpu stop` to free GPU)\x1b[0m")
	return nil
}

func printPiNotes(w io.Writer, info colab.ProxyInfo, piPath string) {
	if piPath == "" {
		return
	}
	fmt.Fprintf(w, "  \x1b[2mpi:\x1b[0m       %s\n", piPath)
	_, trustNote := piagent.PersistCATrust(info.CACertPath)
	line := "  \x1b[32mTrust CA:\x1b[0m " + piagent.CAEnvCommand(info.CACertPath)
	if trustNote != "" {
		line += " \x1b[2m(" + trustNote + ")\x1b[0m"
	}
	fmt.Fprintln(w, line)
	fmt.Fprintf(w, "  \x1b[33mRun:\x1b[0m      \x1b[33m%s\x1b[0m\n", piagent.RunCommand(info.Model))
	if !piagent.HasPi() {
		fmt.Fprintf(w, "  \x1b[2mInstall pi: %s\x1b[0m\n", piagent.InstallCommand())
	}
}

func resolveAndValidateBoot(ctx context.Context, client *http.Client, opts *upOptions, gpuOverride string, eligible []string) (catalog.ModelFit, error) {
	fit, art, targetGPU, err := hf.ResolveArtifact(ctx, client, hf.DefaultAPIURL, opts.model, opts.gpuMode, eligible, nil)
	if err != nil {
		return catalog.ModelFit{}, err
	}
	if fit.Model.Gated && strings.TrimSpace(hf.ResolveToken()) == "" {
		return catalog.ModelFit{}, fmt.Errorf("%s is gated on Hugging Face: set HF_TOKEN", fit.Model.ID)
	}
	opts.artifact = &art
	if gpuOverride != "" {
		targetGPU = gpuOverride
	}
	if _, _, _, err := buildBootForOptions(*opts, targetGPU); err != nil {
		return catalog.ModelFit{}, err
	}
	return fit, nil
}

func buildBootForOptions(opts upOptions, gpu string) (string, string, colab.LaunchPlan, error) {
	tok := hf.ResolveToken()
	normRepo := hf.NormalizeRepoInput(opts.model)
	if opts.artifact != nil && len(opts.artifact.Files) > 0 {
		art := colab.Artifact{
			Repo: normRepo, Files: opts.artifact.Files, MMProj: opts.artifact.MMProj,
			Bytes: opts.artifact.Bytes, Vision: opts.artifact.Vision, Spec: opts.artifact.Spec, DraftToks: opts.artifact.DraftToks,
		}
		plan, err := colab.NewLaunchPlan(art, gpu, opts.ctxLen)
		if err != nil {
			return "", "", colab.LaunchPlan{}, err
		}
		rm, cmd, err := colab.BuildPlanCommand(plan, tok)
		return rm, cmd, plan, err
	}
	rm, cmd := colab.BuildBootCommand(normRepo, tok, opts.ctxLen)
	return rm, cmd, colab.LaunchPlan{Engine: colab.EngineLlama, Parallel: 1}, nil
}
