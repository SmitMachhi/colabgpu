// cmd_tui_models.go handles parallel HF category prefetch, in-place loading, and manual GGUF entry.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func waitCategoryInPlace(f *os.File, out io.Writer, sum tui.ComputeSummary, store *categoryStore, catID string) (hfResult, bool) {
	res, ch, ok := store.lookup(catID)
	if ok {
		return res, true
	}
	if ch == nil {
		return hfResult{}, false
	}
	tick, i := time.NewTicker(75*time.Millisecond), 0
	defer tick.Stop()
	for {
		tui.RenderStepModelLoading(out, sum, i)
		select {
		case res := <-ch:
			store.save(catID, res)
			return res, true
		case <-tick.C:
			i++
			if tui.HasQueuedInput(f) {
				return hfResult{}, false
			}
		}
	}
}

type modelSelection struct {
	modelID, gpu, rt string
	ctxLen           int
}

func pickModelStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, store *categoryStore) (sel modelSelection, goBack, quit bool, err error) {
	activeIdx, notice, searchLabel := 0, "", ""
	var customFits []catalog.ModelFit
	pf := newPreviewPrefetcher(ctx, 120*time.Millisecond, func(fCtx context.Context, raw string) previewResult { return resolveArtifactPreview(fCtx, sum, raw) })
	defer pf.Close()
	for {
		cats := store.categories()
		if activeIdx >= len(cats) {
			activeIdx = 0
		}
		sum.Categories, sum.ActiveCategory = store.labels(), activeIdx
		fits := customFits
		if fits == nil && searchLabel == "" {
			fits, notice = resolveStep2CategoryFits(f, out, &sum, store, cats[activeIdx].ID, notice)
		}
		pick, merr := tui.PickModelWithHover(f, out, sum, fits, searchLabel, notice, func(id string) { pf.Hover(id+"@"+sum.SelectedGPU, id) })
		if merr != nil || pick.GoBack || pick.Quit {
			return modelSelection{}, pick.GoBack, pick.Quit, merr
		}
		if pick.CatDelta != 0 {
			activeIdx = (activeIdx + pick.CatDelta + len(cats)) % len(cats)
			customFits, searchLabel, notice = nil, "", ""
			continue
		}
		if !pick.OpenManual {
			s, sq, retry, qm, msg := confirmModelPick(ctx, f, out, sum, pick.ModelID, pf)
			if qm || !retry {
				return s, false, qm, nil
			}
			if sq != "" {
				customFits, searchLabel, notice = runFallbackSearch(ctx, out, sum.SelectedGPU, sq)
			} else {
				notice = msg
			}
			continue
		}
		s, found, qLabel, qm := runManualGGUFStep(ctx, f, out, sum, pick.ManualSeed, pf)
		if qm || s.modelID != "" {
			return s, false, qm, nil
		}
		if len(found) > 0 {
			customFits, searchLabel, notice = found, qLabel, ""
		}
	}
}

func runFallbackSearch(ctx context.Context, out io.Writer, gpu, q string) ([]catalog.ModelFit, string, string) {
	hr := waitWithSpinner(out, "Searching Hugging Face", "Fetching "+q+"...", startHFCategory(ctx, gpu, "", q, 15))
	if hr.err != nil {
		return nil, "", hr.err.Error()
	}
	if len(hr.fits) == 0 {
		return nil, "", fmt.Sprintf("No GGUF models matched %q", q)
	}
	return hr.fits, q, ""
}

func resolveStep2CategoryFits(f *os.File, out io.Writer, sum *tui.ComputeSummary, store *categoryStore, catID, curNotice string) ([]catalog.ModelFit, string) {
	res, ready := waitCategoryInPlace(f, out, *sum, store, catID)
	sum.Categories = store.labels()
	if !ready {
		return nil, curNotice
	}
	if res.err != nil {
		return nil, res.err.Error()
	}
	return cloneWithBench(res.fits, *sum), curNotice
}

func confirmModelPick(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, modelID string, pf *previewPrefetcher) (sel modelSelection, searchGGUF string, retry, quit bool, notice string) {
	po := resolveAndPreviewModel(ctx, f, out, sum, modelID, pf)
	if po.quit {
		return modelSelection{}, "", false, true, ""
	}
	if po.searchGGUF != "" {
		return modelSelection{}, po.searchGGUF, true, false, ""
	}
	if po.errMsg != "" || !po.deploy {
		return modelSelection{}, "", true, false, po.errMsg
	}
	return modelSelection{modelID: modelID, gpu: po.pickedGPU, rt: po.pickedRT, ctxLen: po.ctxLen}, "", false, false, ""
}

func runManualGGUFStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, seed string, pf *previewPrefetcher) (sel modelSelection, found []catalog.ModelFit, label string, quit bool) {
	val, notice := seed, ""
	for {
		entered, back, q := tui.PromptManualGGUF(f, out, sum, val, notice)
		if q || back {
			return modelSelection{}, nil, "", q
		}
		val = entered
		norm := hf.NormalizeRepoInput(entered)
		if strings.Contains(norm, "/") {
			po := resolveAndPreviewModel(ctx, f, out, sum, norm, pf)
			if po.quit {
				return modelSelection{}, nil, "", true
			}
			if po.searchGGUF != "" {
				fnd, lbl, msg := runFallbackSearch(ctx, out, sum.SelectedGPU, po.searchGGUF)
				if len(fnd) > 0 {
					return modelSelection{}, fnd, lbl, false
				}
				notice = msg
				continue
			}
			if po.errMsg != "" {
				notice = po.errMsg
				continue
			}
			if po.deploy {
				return modelSelection{modelID: norm, gpu: po.pickedGPU, rt: po.pickedRT, ctxLen: po.ctxLen}, nil, "", false
			}
			notice = ""
			continue
		}
		hr := waitWithSpinner(out, "Searching Hugging Face", "Fetching "+entered+"...", startHFCategory(ctx, sum.SelectedGPU, "", entered, 15))
		if hr.err != nil {
			notice = hr.err.Error()
		} else if len(hr.fits) == 0 {
			notice = fmt.Sprintf("No GGUF models matched %q — try another keyword or org/repo", entered)
		} else {
			return modelSelection{}, hr.fits, entered, false
		}
	}
}
