// hf_store.go prefetches live Hugging Face Trending models and dynamically discovers family fork tabs.
package main

import (
	"context"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/hf"
)

type categoryStore struct {
	mu   sync.Mutex
	cats []hf.Category
	ch   map[string]<-chan hfResult
	done map[string]hfResult
}

func newCategoryStore(ctx context.Context) *categoryStore {
	s := &categoryStore{
		cats: hf.Categories(),
		ch:   make(map[string]<-chan hfResult),
		done: make(map[string]hfResult),
	}
	s.startLiveTrending(ctx)
	return s
}

func (s *categoryStore) startLiveTrending(ctx context.Context) {
	ch := make(chan hfResult, 1)
	s.ch["trending"] = ch
	go func() {
		client, bench := auth.NewHTTPClient(12*time.Second), catalog.LoadBench(benchPath())
		fits, families, err := hf.FetchTrendingWithFamilies(ctx, client, hf.DefaultAPIURL, []string{"G4"}, bench, 15, 4)
		res := hfResult{fits, err}
		s.mu.Lock()
		s.done["trending"] = res
		if err == nil && len(families) > 0 {
			s.cats = append(hf.Categories(), families...)
			for _, f := range families {
				s.ch[f.ID] = startHFCategory(ctx, "G4", f.ID, "", 15)
			}
		}
		s.mu.Unlock()
		ch <- res
	}()
}

func (s *categoryStore) categories() []hf.Category {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]hf.Category(nil), s.cats...)
}

func (s *categoryStore) labels() []string {
	cats := s.categories()
	labels := make([]string, len(cats))
	for i, c := range cats {
		labels[i] = c.Label
	}
	return labels
}

func (s *categoryStore) lookup(catID string) (hfResult, <-chan hfResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.done[catID]; ok {
		return r, nil, true
	}
	ch := s.ch[catID]
	if ch == nil {
		ch = startHFCategory(context.Background(), "", catID, "", 15)
		s.ch[catID] = ch
	}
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
