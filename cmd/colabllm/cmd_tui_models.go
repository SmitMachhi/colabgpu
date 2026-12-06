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

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tui"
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

func pickModelStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, store *categoryStore) (modelID string, goBack, quit bool, err error) {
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
