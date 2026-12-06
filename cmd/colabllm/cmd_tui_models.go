// cmd_tui_models.go handles live Hugging Face category tabs, search, and caching for Step 2.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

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
	cats, activeIdx, notice, searchLabel := hf.Categories(), 0, "", ""
	sum.Categories = categoryLabels()
	var customFits []catalog.ModelFit
	for {
		sum.ActiveCategory = activeIdx
		fits := customFits
		if fits == nil && searchLabel == "" {
			var lerr error
			if fits, lerr = loadCategoryTab(ctx, out, sum.SelectedGPU, cats[activeIdx], catCache); lerr != nil {
				notice = lerr.Error()
			}
		}
		pick, merr := tui.PickModel(f, out, sum, fits, searchLabel, notice)
		if merr != nil || pick.GoBack || pick.Quit {
			return "", pick.GoBack, pick.Quit, merr
		}
		if pick.CatDelta != 0 {
			activeIdx = (activeIdx + pick.CatDelta + len(cats)) % len(cats)
			customFits, searchLabel, notice = nil, "", ""
			continue
		}
		if !pick.OpenManual {
			return pick.ModelID, false, false, nil
		}
		id, found, qLabel, qm := runManualGGUFStep(ctx, f, out, sum, pick.ManualSeed)
		if qm {
			return "", false, true, nil
		}
		if id != "" {
			return id, false, false, nil
		}
		if len(found) > 0 {
			customFits, searchLabel, notice = found, qLabel, ""
		}
	}
}

func runManualGGUFStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, seed string) (modelID string, found []catalog.ModelFit, label string, quit bool) {
	val, notice := seed, ""
	for {
		entered, back, q := tui.PromptManualGGUF(f, out, sum, val, notice)
		if q || back {
			return "", nil, "", q
		}
		val = entered
		norm := hf.NormalizeRepoInput(entered)
		if strings.Contains(norm, "/") {
			hr := waitWithSpinner(out, "Verifying Hugging Face model", "Checking "+norm+"...", startHFCategory(ctx, sum.SelectedGPU, "", norm, 1))
			if msg := validateDirectRepo(hr, norm); msg != "" {
				notice = msg
				continue
			}
			return norm, nil, "", false
		}
		hr := waitWithSpinner(out, "Searching Hugging Face", "Fetching "+entered+"...", startHFCategory(ctx, sum.SelectedGPU, "", entered, 15))
		if hr.err != nil {
			notice = hr.err.Error()
		} else if len(hr.fits) == 0 {
			notice = fmt.Sprintf("No GGUF models matched %q — try another keyword or org/repo", entered)
		} else {
			return "", hr.fits, entered, false
		}
	}
}

func validateDirectRepo(hr hfResult, norm string) string {
	if hr.err != nil {
		return hr.err.Error()
	}
	if len(hr.fits) == 0 || hr.fits[0].Model.Q4Bytes <= 0 {
		return fmt.Sprintf("No GGUF weights found in %s", norm)
	}
	if hr.fits[0].Model.Gated && hf.ResolveToken() == "" {
		return fmt.Sprintf("%s is gated — accept terms on Hugging Face & set HF_TOKEN", hr.fits[0].Model.ID)
	}
	return ""
}
