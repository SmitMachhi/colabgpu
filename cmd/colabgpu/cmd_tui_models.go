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
		pick, merr := tui.PickModel(f, out, sum, fits, searchLabel, notice)
		if merr != nil || pick.GoBack || pick.Quit {
			return modelSelection{}, pick.GoBack, pick.Quit, merr
		}
		if pick.CatDelta != 0 {
			activeIdx = (activeIdx + pick.CatDelta + len(cats)) % len(cats)
			customFits, searchLabel, notice = nil, "", ""
			continue
		}
		if !pick.OpenManual {
			s, backToPick, qm, msg := confirmModelPick(ctx, f, out, sum, pick.ModelID)
			if qm || !backToPick {
				return s, false, qm, nil
			}
			notice = msg
			continue
		}
		s, found, qLabel, qm := runManualGGUFStep(ctx, f, out, sum, pick.ManualSeed)
		if qm || s.modelID != "" {
			return s, false, qm, nil
		}
		if len(found) > 0 {
			customFits, searchLabel, notice = found, qLabel, ""
		}
	}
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

func confirmModelPick(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, modelID string) (sel modelSelection, retry, quit bool, notice string) {
	dep, pg, pr, ctxLen, qm, errMsg := resolveAndPreviewModel(ctx, f, out, sum, modelID)
	if qm {
		return modelSelection{}, false, true, ""
	}
	if errMsg != "" || !dep {
		return modelSelection{}, true, false, errMsg
	}
	return modelSelection{modelID: modelID, gpu: pg, rt: pr, ctxLen: ctxLen}, false, false, ""
}

func runManualGGUFStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, seed string) (sel modelSelection, found []catalog.ModelFit, label string, quit bool) {
	val, notice := seed, ""
	for {
		entered, back, q := tui.PromptManualGGUF(f, out, sum, val, notice)
		if q || back {
			return modelSelection{}, nil, "", q
		}
		val = entered
		norm := hf.NormalizeRepoInput(entered)
		if strings.Contains(norm, "/") {
			dep, pg, pr, ctxLen, qm, errMsg := resolveAndPreviewModel(ctx, f, out, sum, norm)
			if qm {
				return modelSelection{}, nil, "", true
			}
			if errMsg != "" {
				notice = errMsg
				continue
			}
			if dep {
				return modelSelection{modelID: norm, gpu: pg, rt: pr, ctxLen: ctxLen}, nil, "", false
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
