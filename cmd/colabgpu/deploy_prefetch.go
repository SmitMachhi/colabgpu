// deploy_prefetch.go debounces Step 2 hover metadata lookups and drops stale out-of-order results.
package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

type previewPrefetcher struct {
	root       context.Context
	debounce   time.Duration
	fetch      func(context.Context, string) previewResult
	mu         sync.Mutex
	cache      map[string]previewResult
	pendingKey string
	seq        atomic.Uint64
	timer      *time.Timer
	cancel     context.CancelFunc
}

func newPreviewPrefetcher(ctx context.Context, debounce time.Duration, fetch func(context.Context, string) previewResult) *previewPrefetcher {
	if ctx == nil {
		ctx = context.Background()
	}
	if debounce <= 0 {
		debounce = 120 * time.Millisecond
	}
	return &previewPrefetcher{
		root:     ctx,
		debounce: debounce,
		fetch:    fetch,
		cache:    make(map[string]previewResult),
	}
}

func (p *previewPrefetcher) Hover(key, rawModel string) {
	if p == nil || p.fetch == nil || key == "" {
		return
	}
	p.mu.Lock()
	if _, cached := p.cache[key]; cached {
		p.mu.Unlock()
		return
	}
	if p.pendingKey == key {
		p.mu.Unlock()
		return
	}
	mySeq := p.seq.Add(1)
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.pendingKey = key
	p.timer = time.AfterFunc(p.debounce, func() {
		if p.seq.Load() != mySeq || p.root.Err() != nil {
			return
		}
		fCtx, cancel := context.WithCancel(p.root)
		p.mu.Lock()
		if p.seq.Load() != mySeq {
			p.mu.Unlock()
			cancel()
			return
		}
		p.cancel = cancel
		p.mu.Unlock()
		res := p.fetch(fCtx, rawModel)
		aborted := fCtx.Err() != nil
		cancel()
		p.mu.Lock()
		if p.seq.Load() == mySeq {
			p.pendingKey = ""
			if !aborted && res.err == nil {
				p.cache[key] = res
			}
		}
		p.mu.Unlock()
	})
	p.mu.Unlock()
}

func (p *previewPrefetcher) Get(key string) (previewResult, bool) {
	if p == nil {
		return previewResult{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	res, ok := p.cache[key]
	return res, ok
}

func (p *previewPrefetcher) Close() {
	if p == nil {
		return
	}
	p.seq.Add(1)
	p.mu.Lock()
	p.pendingKey = ""
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.mu.Unlock()
}
