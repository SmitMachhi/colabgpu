// cmd_tui_models.go handles live Hugging Face category tabs, search, and caching for Step 2.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

func startHFCategory(ctx context.Context, gpu, category, query string, limit int) <-chan hfResult {
	ch := make(chan hfResult, 1)
	go func() {
		fits, err := fetchModelsForCategory(ctx, gpu, category, query, limit)
		ch <- hfResult{fits, err}
	}()
	return ch
}

func resolveDefaultFits(out io.Writer, eligible []string, hfCh <-chan hfResult) ([]catalog.ModelFit, error) {
	hr := waitWithSpinner(out, "Loading Hugging Face GGUF models", "Fetching live Q4 sizes...", hfCh)
	if hr.err != nil {
		return nil, hr.err
	}
	if len(eligible) > 0 {
		applyBenchGPU(hr.fits, eligible[0])
	}
	return hr.fits, nil
}

func categoryLabels() []string {
	cats := hf.Categories()
	labels := make([]string, len(cats))
	for i, c := range cats {
		labels[i] = c.Label
	}
	return labels
}

func loadCategoryTab(ctx context.Context, out io.Writer, gpu string, cat hf.Category, cache map[string][]catalog.ModelFit) ([]catalog.ModelFit, error) {
	if fits, ok := cache[cat.ID]; ok {
		return fits, nil
	}
	hr := waitWithSpinner(out, "Loading "+cat.Label+" models", "Fetching live Hugging Face GGUFs...", startHFCategory(ctx, gpu, cat.ID, "", 15))
	if hr.err != nil {
		return nil, hr.err
	}
	if gpu != "" {
		applyBenchGPU(hr.fits, gpu)
	}
	cache[cat.ID] = hr.fits
	return hr.fits, nil
}

func pickModelStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, catCache map[string][]catalog.ModelFit) (modelID string, goBack, quit bool, err error) {
	cats, activeIdx, notice := hf.Categories(), 0, ""
	sum.Categories = categoryLabels()
	var customFits []catalog.ModelFit
	for {
		sum.ActiveCategory = activeIdx
		fits := customFits
		if fits == nil {
			var lerr error
			if fits, lerr = loadCategoryTab(ctx, out, sum.SelectedGPU, cats[activeIdx], catCache); lerr != nil {
				notice = lerr.Error()
			}
		}
		picked, delta, isQuery, back, q, merr := tui.PickModel(f, out, sum, fits, notice)
		if merr != nil || back || q {
			return "", back, q, merr
		}
		if delta != 0 {
			activeIdx = (activeIdx + delta + len(cats)) % len(cats)
			customFits, notice = nil, ""
			continue
		}
		if !isQuery {
			return picked, false, false, nil
		}
		hr := waitWithSpinner(out, "Searching Hugging Face", "Fetching "+picked+"...", startHFCategory(ctx, sum.SelectedGPU, "", picked, 15))
		if hr.err != nil {
			notice = hr.err.Error()
		} else if len(hr.fits) == 0 {
			notice = fmt.Sprintf("No GGUF models matched %q", picked)
		} else {
			customFits, notice = hr.fits, ""
		}
	}
}
