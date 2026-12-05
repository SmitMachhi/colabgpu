// cmd_tui.go drives the calm 3-step interactive terminal wizard.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/opencode"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

func runTUI(ctx context.Context, in io.Reader, out io.Writer) error {
	f, ok := in.(*os.File)
	if !ok {
		printUsage(out)
		return nil
	}
	payload, err := gatherLS(ctx, "", "", "", 18100)
	if errors.Is(err, auth.ErrNotAuthenticated) {
		if lerr := cmdLogin(ctx, nil, f, out); lerr != nil {
			return lerr
		}
		payload, err = gatherLS(ctx, "", "", "", 18100)
	}
	if err != nil {
		return err
	}
	return runWizardLoop(ctx, f, out, summaryFromPayload(payload), payload.Models)
}

func runWizardLoop(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, defaultFits []catalog.ModelFit) error {
	stopScreen, err := tui.BeginScreen(f, out)
	if err != nil {
		return err
	}
	defer func() {
		if stopScreen != nil {
			stopScreen()
		}
	}()

	busy := make(map[string]bool)
	gpuNotice, pendingModel := "", ""
	for {
		gpu, quit, perr := tui.PickGPU(f, out, sum, firstAvailableGPU(sum.EligibleGPUs, busy), gpuNotice, busy)
		if perr != nil || quit {
			return perr
		}
		sum.SelectedGPU, gpuNotice = gpu, ""
		modelID := pendingModel
		if modelID == "" {
			var goBack, quitM bool
			if modelID, goBack, quitM, err = pickModelStep(ctx, f, out, sum, defaultFits); err != nil || quitM {
				return err
			} else if goBack {
				continue
			}
		}
		stopScreen()
		stopScreen = nil
		derr := deployAndServeInteractive(ctx, modelID, gpu, f, out)
		if !errors.Is(derr, errGPUBusy) {
			return derr
		}
		busy[gpu], pendingModel = true, modelID
		gpuNotice = fmt.Sprintf("%s is busy on Colab — pick another GPU for %s", gpu, modelID)
		if stopScreen, err = tui.BeginScreen(f, out); err != nil {
			return derr
		}
	}
}

func pickModelStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, defaultFits []catalog.ModelFit) (modelID string, goBack, quit bool, err error) {
	fits, notice := defaultFits, ""
	for {
		picked, isQuery, back, q, merr := tui.PickModel(f, out, sum, fits, notice)
		if merr != nil || back || q || !isQuery {
			return picked, back, q, merr
		}
		found, ferr := fetchModelsForQuery(ctx, sum.SelectedGPU, picked)
		if ferr != nil {
			notice = ferr.Error()
		} else if len(found) == 0 {
			notice = fmt.Sprintf("No GGUF models matched %q", picked)
		} else {
			fits, notice = found, ""
		}
	}
}

func firstAvailableGPU(gpus []string, busy map[string]bool) int {
	for i, g := range gpus {
		if !busy[g] {
			return i
		}
	}
	return 0
}

func deployAndServeInteractive(ctx context.Context, modelID, gpuCode string, in io.Reader, out io.Writer) error {
	return startInteractiveSession(ctx, modelID, gpuCode, 18100, in, out, func(info colab.ProxyInfo) string {
		cfgPath, err := opencode.Configure("", info)
		if err != nil {
			return "error: " + err.Error()
		}
		return cfgPath
	})
}
