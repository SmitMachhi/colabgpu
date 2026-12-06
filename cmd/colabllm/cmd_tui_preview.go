// cmd_tui_preview.go resolves live HF quant metadata and runs the pre-deploy TPS/TTFT preview.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

type previewResult struct {
	est   catalog.PerfEstimate
	gated bool
	err   error
}

func resolveAndPreviewModel(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, rawModel string) (deploy, quit bool, errMsg string) {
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
	pr := waitWithSpinner(out, "Analyzing hardware fit", "Fetching GGUF quants & estimating speed for "+rawModel+"...", ch)
	if pr.err != nil {
		return false, false, pr.err.Error()
	}
	dep, _, q := tui.ConfirmModelPreview(f, out, sum, pr.est)
	return dep, q, ""
}
