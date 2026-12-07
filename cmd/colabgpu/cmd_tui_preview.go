// cmd_tui_preview.go resolves live HF quant metadata and runs the pre-deploy hardware fit preview.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

type previewResult struct {
	est   catalog.PerfEstimate
	gated bool
	err   error
}

func resolveAndPreviewModel(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, rawModel string) (deploy bool, pickedGPU, pickedRT string, ctxLen int, quit bool, errMsg string) {
	changedGPU := false
	for {
		pr := fetchPreviewEstimate(ctx, out, sum, rawModel)
		if pr.err != nil {
			return false, "", "", 0, false, pr.err.Error()
		}
		var act tui.PreviewAction
		act, ctxLen = tui.ConfirmModelPreviewChoice(f, out, sum, pr.est, ctxLen)
		switch act {
		case tui.PreviewDeploy:
			if !changedGPU {
				return true, "", "", ctxLen, false, ""
			}
			return true, sum.SelectedGPU, pickedRT, ctxLen, false, ""
		case tui.PreviewPickGPU:
			c, cancel, perr := tui.PickGPU(f, out, sum, 0, "Pick hardware for "+pr.est.ModelID, nil)
			if perr == nil && !cancel {
				sum.SelectedGPU, pickedRT, changedGPU = c.GPU, c.RuntimeName, true
			}
		case tui.PreviewEditModel:
			return false, "", "", 0, false, ""
		case tui.PreviewQuit:
			return false, "", "", 0, true, ""
		}
	}
}

func fetchPreviewEstimate(ctx context.Context, out io.Writer, sum tui.ComputeSummary, rawModel string) previewResult {
	ch := make(chan previewResult, 1)
	go func() {
		client, bench := auth.NewHTTPClient(12*time.Second), catalog.LoadBench(benchPath())
		fit, targetGPU, qLabel, qBytes, err := hf.ResolveRepoForGPU(ctx, client, hf.DefaultAPIURL, rawModel, sum.SelectedGPU, sum.EligibleGPUs, bench)
		if err != nil {
			ch <- previewResult{err: err}
			return
		}
		if qBytes <= 0 {
			ch <- previewResult{err: fmt.Errorf("no GGUF weights found in %s", fit.Model.ID)}
			return
		}
		if fit.Model.Gated && hf.ResolveToken() == "" {
			ch <- previewResult{gated: true, err: fmt.Errorf("%s is gated — accept terms on Hugging Face & set HF_TOKEN", fit.Model.ID)}
			return
		}
		est := catalog.EstimatePerf(fit.Model, sum.SelectedGPU, sum.EligibleGPUs, qLabel, qBytes, bench[fit.Model.ID+"@"+targetGPU])
		ch <- previewResult{est: est}
	}()
	return waitWithSpinner(out, "Analyzing hardware fit", "Fetching GGUF quants for "+rawModel+"...", ch)
}

func cloneWithBench(src []catalog.ModelFit, sum tui.ComputeSummary) []catalog.ModelFit {
	out := append([]catalog.ModelFit(nil), src...)
	gpu := sum.SelectedGPU
	if (gpu == "" || strings.EqualFold(gpu, "auto")) && len(sum.EligibleGPUs) > 0 {
		gpu = sum.EligibleGPUs[0]
	}
	if gpu != "" {
		applyBenchGPU(out, gpu)
	}
	return out
}
