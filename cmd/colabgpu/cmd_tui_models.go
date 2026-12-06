// cmd_tui_models.go handles parallel HF category prefetch, in-place loading, and manual GGUF entry.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

type categoryStore struct {
	mu   sync.Mutex
	ch   map[string]<-chan hfResult
	done map[string]hfResult
}

func newCategoryStore(ctx context.Context) *categoryStore {
	s := &categoryStore{
		ch:   make(map[string]<-chan hfResult),
		done: make(map[string]hfResult),
	}
	for _, cat := range hf.Categories() {
		s.ch[cat.ID] = startHFCategory(ctx, "", cat.ID, "", 15)
	}
	return s
}

func (s *categoryStore) lookup(catID string) (hfResult, <-chan hfResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.done[catID]; ok {
		return r, nil, true
	}
	ch := s.ch[catID]
	select {
	case r := <-ch:
		s.done[catID] = r
		return r, nil, true
	default:
		return hfResult{}, ch, false
	}
}

func (s *categoryStore) save(catID string, res hfResult) {
	s.mu.Lock()
	s.done[catID] = res
	s.mu.Unlock()
}

func startHFCategory(ctx context.Context, gpu, category, query string, limit int) <-chan hfResult {
	ch := make(chan hfResult, 1)
	go func() {
		fits, err := fetchModelsForCategory(ctx, gpu, category, query, limit)
		ch <- hfResult{fits, err}
	}()
	return ch
}

func categoryLabels() []string {
	cats := hf.Categories()
	labels := make([]string, len(cats))
	for i, c := range cats {
		labels[i] = c.Label
	}
	return labels
}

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

func pickModelStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, store *categoryStore) (modelID, pickedGPU, pickedRT string, goBack, quit bool, err error) {
	cats, activeIdx, notice, searchLabel := hf.Categories(), 0, "", ""
	sum.Categories = categoryLabels()
	var customFits []catalog.ModelFit
	for {
		sum.ActiveCategory = activeIdx
		fits := customFits
		if fits == nil && searchLabel == "" {
			if res, ready := waitCategoryInPlace(f, out, sum, store, cats[activeIdx].ID); ready {
				if res.err != nil {
					notice = res.err.Error()
				} else {
					fits = cloneWithBench(res.fits, sum)
				}
			}
		}
		pick, merr := tui.PickModel(f, out, sum, fits, searchLabel, notice)
		if merr != nil || pick.GoBack || pick.Quit {
			return "", "", "", pick.GoBack, pick.Quit, merr
		}
		if pick.CatDelta != 0 {
			activeIdx = (activeIdx + pick.CatDelta + len(cats)) % len(cats)
			customFits, searchLabel, notice = nil, "", ""
			continue
		}
		if !pick.OpenManual {
			id, pg, pr, backToPick, qm, msg := confirmModelPick(ctx, f, out, sum, pick.ModelID, searchLabel)
			if qm {
				return "", "", "", false, true, nil
			}
			if backToPick {
				notice = msg
				continue
			}
			return id, pg, pr, false, false, nil
		}
		id, pg, pr, found, qLabel, qm := runManualGGUFStep(ctx, f, out, sum, pick.ManualSeed)
		if qm {
			return "", "", "", false, true, nil
		}
		if id != "" {
			return id, pg, pr, false, false, nil
		}
		if len(found) > 0 {
			customFits, searchLabel, notice = found, qLabel, ""
		}
	}
}

func confirmModelPick(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, modelID, searchLabel string) (id, pg, pr string, retry, quit bool, notice string) {
	if searchLabel == "" {
		return modelID, "", "", false, false, ""
	}
	dep, pg, pr, qm, errMsg := resolveAndPreviewModel(ctx, f, out, sum, modelID)
	if qm {
		return "", "", "", false, true, ""
	}
	if errMsg != "" || !dep {
		return "", "", "", true, false, errMsg
	}
	return modelID, pg, pr, false, false, ""
}

func runManualGGUFStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, seed string) (modelID, gpu, rt string, found []catalog.ModelFit, label string, quit bool) {
	val, notice := seed, ""
	for {
		entered, back, q := tui.PromptManualGGUF(f, out, sum, val, notice)
		if q || back {
			return "", "", "", nil, "", q
		}
		val = entered
		norm := hf.NormalizeRepoInput(entered)
		if strings.Contains(norm, "/") {
			dep, pg, pr, qm, errMsg := resolveAndPreviewModel(ctx, f, out, sum, norm)
			if qm {
				return "", "", "", nil, "", true
			}
			if errMsg != "" {
				notice = errMsg
				continue
			}
			if dep {
				return norm, pg, pr, nil, "", false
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
			return "", "", "", hr.fits, entered, false
		}
	}
}
