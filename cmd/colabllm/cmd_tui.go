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
	stopScreen, err := tui.BeginScreen(f, out)
	if err != nil {
		return err
	}
	defer stopScreen()

	return runWizardLoop(ctx, f, out, stopScreen, summaryFromPayload(payload), payload.Models)
}

func runWizardLoop(ctx context.Context, f *os.File, out io.Writer, stopScreen func(), sum tui.ComputeSummary, defaultFits []catalog.ModelFit) error {
	for {
		gpu, quit, perr := tui.PickGPU(f, out, sum)
		if perr != nil || quit {
			return perr
		}
		sum.SelectedGPU = gpu
		fits, notice := defaultFits, ""
		for {
			modelID, isQuery, goBack, quitM, merr := tui.PickModel(f, out, sum, fits, notice)
			if merr != nil || quitM {
				return merr
			}
			if goBack {
				break
			}
			if !isQuery {
				stopScreen()
				return deployAndServeInteractive(ctx, modelID, gpu, f, out)
			}
			found, ferr := fetchModelsForQuery(ctx, gpu, modelID)
			if ferr != nil {
				notice = ferr.Error()
			} else if len(found) == 0 {
				notice = fmt.Sprintf("No GGUF models matched %q", modelID)
			} else {
				fits, notice = found, ""
			}
		}
	}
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
