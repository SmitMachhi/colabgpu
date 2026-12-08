package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/infer"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2ETurboBadgeAndPreviewLadder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/artifact-manifest.json"):
			_, _ = io.WriteString(w, `{"sources":{"dflash2":{}},"conversion":{"recipe_details":{"vision":{}}},"runtime":{"dflash2_draft_tokens":{"recommended":7}}}`)
		case r.URL.Path == "/models" && r.URL.Query().Get("search") == "-NInfer":
			_, _ = io.WriteString(w, `[{"id":"neroued/Qwen4-35B-A3B-NInfer","pipeline_tag":"text-generation","downloads":900,"likes":80},{"id":"WaveCut/Qwen4-35B-A3B-ngram-table-NInfer-v3","downloads":500,"likes":10}]`)
		case r.URL.Path == "/models" && r.URL.Query().Get("search") == "ninfer":
			if r.URL.Query().Get("filter") == "gguf" {
				_, _ = io.WriteString(w, `[]`)
			} else {
				_, _ = io.WriteString(w, `[{"id":"neroued/Qwen4-35B-A3B-NInfer","pipeline_tag":"image-text-to-text","downloads":900,"likes":80}]`)
			}
		case r.URL.Path == "/models":
			_, _ = io.WriteString(w, `[{"id":"Qwen/Qwen4-35B-A3B-GGUF","pipeline_tag":"text-generation","downloads":800,"likes":50,"gguf":{"total":35000000000}}]`)
		case strings.HasPrefix(r.URL.Path, "/models/"):
			repo := strings.TrimPrefix(r.URL.Path, "/models/")
			if strings.Contains(repo, "NInfer") {
				_, _ = io.WriteString(w, `{"id":"neroued/Qwen4-35B-A3B-NInfer","pipeline_tag":"text-generation","siblings":[{"rfilename":"model.ninfer","size":22000000000},{"rfilename":"artifact-manifest.json","size":128}]}`)
			} else {
				_, _ = io.WriteString(w, `{"id":"`+repo+`","siblings":[{"rfilename":"m-Q4_K_M.gguf","size":20000000000}]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fits, _, err := hf.FetchTrendingWithFamilies(context.Background(), srv.Client(), srv.URL+"/models", []string{"G4", "L4"}, nil, 15, 4)
	if err != nil || len(fits) != 2 || !fits[0].Model.IsNinfer || fits[0].Model.Q4Bytes != 22_000_000_000 {
		t.Fatalf("FetchTrendingWithFamilies G4 NInfer merge/size failed: fits=%+v err=%v", fits, err)
	}
	searched, err := hf.SearchCategory(context.Background(), srv.Client(), srv.URL+"/models", "trending", "ninfer", []string{"L4"}, nil, 15)
	if err != nil || len(searched) != 1 || !searched[0].Model.IsNinfer {
		t.Fatalf("SearchCategory(\"ninfer\") failed: searched=%+v err=%v", searched, err)
	}
	autoFiltered := cloneWithBench(fits, tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: []string{"G4", "L4"}})
	l4Filtered := cloneWithBench(fits, tui.ComputeSummary{SelectedGPU: "L4", EligibleGPUs: []string{"G4", "L4"}})
	if len(autoFiltered) != 2 || len(l4Filtered) != 1 || l4Filtered[0].Model.IsNinfer {
		t.Fatalf("cloneWithBench G4 filter mismatch: auto=%d l4=%+v", len(autoFiltered), l4Filtered)
	}
	var step2Out, prevOut, sheetOut bytes.Buffer
	sum := tui.ComputeSummary{SelectedGPU: "G4", EligibleGPUs: []string{"G4", "L4"}, Categories: []string{"Trending"}}
	tui.RenderStepModel(&step2Out, sum, fits, "", "", 1)
	s2 := step2Out.String()
	if !strings.Contains(s2, "⚡ Turbo") || !strings.Contains(s2, "\x1b[?2026h") || !strings.Contains(s2, "\x1b[?2026l") || strings.Contains(s2, "\x1b[2J") {
		t.Fatalf("Step 2 Turbo badge/synchronized frame mismatch:\n%s", s2)
	}

	_, art, tGPU, err := hf.ResolveArtifact(context.Background(), srv.Client(), srv.URL+"/models", "neroued/Qwen4-35B-A3B-NInfer", "auto", []string{"L4", "G4"}, nil)
	if err != nil || !art.IsNinfer || !art.Vision || tGPU != "G4" {
		t.Fatalf("ResolveArtifact silent Auto->G4 failed: art=%+v gpu=%q err=%v", art, tGPU, err)
	}
	est := catalog.PerfEstimate{
		ModelID: "neroued/Qwen4-35B-A3B-NInfer", TargetGPU: "G4", AutoPicked: true,
		VRAMGB: 96, Quant: "NInfer", ModelBytes: 22_000_000_000, IsNinfer: true, Vision: true, MaxParallel: 12,
	}
	tui.RenderModelPreview(&prevOut, sum, est, 3)
	pStr := prevOut.String()
	for _, want := range []string{"64K", "128K", "256K", "512K", "vision", "up to 12 parallel", "Blackwell Turbo", "\x1b[?2026h", "\x1b[?2026l"} {
		if !strings.Contains(pStr, want) {
			t.Fatalf("NInfer preview missing %q:\n%s", want, pStr)
		}
	}
	if strings.Contains(pStr, "\x1b[2J") {
		t.Fatal("preview emitted forbidden ESC[2J")
	}

	tui.RenderNonG4NinferSheet(&sheetOut, "neroued/Qwen4-35B-A3B-NInfer", "L4", true, 0)
	shStr := sheetOut.String()
	for _, want := range []string{"Switch to G4", "Search GGUF build of Qwen4-35B-A3B", "Back to models", "\x1b[?2026h", "\x1b[?2026l"} {
		if !strings.Contains(shStr, want) {
			t.Fatalf("non-G4 sheet missing %q:\n%s", want, shStr)
		}
	}
	if act := tui.PickNonG4NinferSheet(strings.NewReader("\r"), io.Discard, "org/M-NInfer", "L4", true); act != tui.TurboSwitchG4 {
		t.Fatalf("PickNonG4NinferSheet Enter = %v, want TurboSwitchG4", act)
	}
	if act := tui.PickNonG4NinferSheet(&sliceReader{chunks: []string{"\x1b[B", "\r"}}, io.Discard, "org/M-NInfer", "L4", true); act != tui.TurboSearchGGUF {
		t.Fatalf("PickNonG4NinferSheet Down+Enter = %v, want TurboSearchGGUF", act)
	}
	if act := tui.PickNonG4NinferSheet(strings.NewReader("\x03"), io.Discard, "org/M-NInfer", "L4", true); act != tui.TurboQuit {
		t.Fatalf("PickNonG4NinferSheet Ctrl+C = %v, want TurboQuit", act)
	}
	if got := ninferBaseSearchQuery("WaveCut/Qwen4-35B-NInfer-v3"); got != "Qwen4-35B" {
		t.Fatalf("ninferBaseSearchQuery = %q, want Qwen4-35B", got)
	}
	if got := ninferBaseSearchQuery(""); got != "" {
		t.Fatalf("ninferBaseSearchQuery(\"\") = %q, want empty", got)
	}

	var ninferDep, ggufDep bytes.Buffer
	tui.RenderDeploy(&ninferDep, tui.DeployView{Model: "WaveCut/Qwen4-35B-A3B-NInfer-v3", GPU: "G4", Step: 1})
	for _, want := range []string{"Prepare NInfer Turbo runtime", "Download NInfer weights", "Start ninfer-serve & PQC API"} {
		if !strings.Contains(ninferDep.String(), want) {
			t.Fatalf("NInfer deploy screen missing %q:\n%s", want, ninferDep.String())
		}
	}
	tui.RenderDeploy(&ggufDep, tui.DeployView{Model: "unsloth/Qwen4-35B-A3B-GGUF", GPU: "L4", Step: 1})
	if !strings.Contains(ggufDep.String(), "Prepare llama.cpp runtime") {
		t.Fatalf("GGUF deploy screen missing llama.cpp label:\n%s", ggufDep.String())
	}
}

func TestE2EHoverPrefetchStaleDrop(t *testing.T) {
	pf := newPreviewPrefetcher(context.Background(), 40*time.Millisecond, func(ctx context.Context, raw string) previewResult {
		if raw == "org/A" {
			select {
			case <-time.After(220 * time.Millisecond):
			case <-ctx.Done():
				return previewResult{err: ctx.Err()}
			}
		} else {
			time.Sleep(10 * time.Millisecond)
		}
		return previewResult{targetGPU: raw}
	})
	defer pf.Close()

	pf.Hover("A", "org/A")
	time.Sleep(80 * time.Millisecond) // let A start in-flight
	pf.Hover("B", "org/B")
	pf.Hover("B", "org/B") // re-hovering same key must not cancel pending fetch
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if res, ok := pf.Get("B"); ok && res.targetGPU == "org/B" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if res, ok := pf.Get("B"); !ok || res.targetGPU != "org/B" {
		t.Fatalf("expected B cached cleanly, got ok=%v res=%+v", ok, res)
	}
	time.Sleep(260 * time.Millisecond) // well past A's 220ms delay
	if _, ok := pf.Get("A"); ok {
		t.Fatal("stale hover result A poisoned prefetch cache after moving to B")
	}
}

func TestE2ENonBlockingWarmupAndIdleHeader(t *testing.T) {
	gate := make(chan struct{})
	var closeOnce sync.Once
	unlock := func() { closeOnce.Do(func() { close(gate) }) }

	upHeld := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			select {
			case <-gate:
			case <-r.Context().Done():
			}
			w.WriteHeader(http.StatusOK)
			return
		}
	}))
	defer upHeld.Close()
	defer unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	info, err := colab.StartProxy(ctx, nil, colab.Runtime{ConnectionInfo: colab.ConnectionInfo{URL: upHeld.URL}}, colab.ProxyInfo{
		Model: "m", RemoteModel: "m", GPU: "G4", Warming: true,
	}, t.TempDir(), 0, 0, time.Hour, cancel)
	if err != nil {
		t.Fatalf("StartProxy: %v", err)
	}
	client := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 5*time.Second)
	updates, cancelWarm := startBackgroundWarmup(ctx, client, info, nil)
	defer cancelWarm()

	var out bytes.Buffer
	ready := atomic.Bool{}
	ready.Store(true)
	start := time.Now()
	act, _ := tui.RunDeployedLoop(strings.NewReader("\x03"), &out, info, "", nil, updates, func() bool { return ready.Swap(false) })
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond || act != tui.ActionStop {
		t.Fatalf("RunDeployedLoop blocked or wrong act: act=%v elapsed=%v", act, elapsed)
	}
	if !strings.Contains(out.String(), "warming…") {
		t.Fatalf("Step 3 missing warming indicator:\n%s", out.String())
	}

	var sawLeakHeader atomic.Bool
	upFast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(colab.InternalWarmupHeader) != "" {
			sawLeakHeader.Store(true)
		}
		time.Sleep(150 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"1\"}}],\"timings\":{\"predicted_n\":16,\"predicted_per_second\":320.5}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upFast.Close()

	var slept atomic.Int32
	lCtx, lCancel := context.WithCancel(context.Background())
	defer lCancel()
	lInfo, err := colab.StartLazyProxy(lCtx, colab.LazyConfig{
		StateDir: t.TempDir(), Port: 0, DefaultModel: "m", Idle: 180 * time.Millisecond, IdleTick: 30 * time.Millisecond,
		Wake: func(context.Context, string) (colab.WakeTarget, error) {
			return colab.WakeTarget{Info: colab.ProxyInfo{Model: "m", RemoteModel: "m", GPU: "G4"}, Conn: colab.ConnectionInfo{URL: upFast.URL}}, nil
		},
		Sleep: func(colab.WakeTarget) { slept.Add(1) },
	}, lCancel)
	if err != nil {
		t.Fatalf("StartLazyProxy: %v", err)
	}
	lc := pqc.ClientHTTP("127.0.0.1", lInfo.CACertPath, 5*time.Second)
	// First regular request wakes proxy and stamps lastAct.
	if _, err := infer.ChatStreamStats(lCtx, lc, lInfo.LocalURL, lInfo.APIKey, "m", "hi", io.Discard, false); err != nil {
		t.Fatalf("wake chat: %v", err)
	}
	// Warmup finishes after ~150ms (cumulative elapsed > 300ms > 180ms idle). Because warmup must NOT reset lastAct, proxy sleeps immediately on next reap tick.
	st, err := infer.WarmupStreamStats(lCtx, lc, lInfo.LocalURL, lInfo.APIKey, "m", 64)
	if err != nil || st.TPS < 300 || sawLeakHeader.Load() {
		t.Fatalf("WarmupStreamStats=(%+v, err=%v) headerLeak=%v", st, err, sawLeakHeader.Load())
	}
	time.Sleep(80 * time.Millisecond)
	if slept.Load() == 0 {
		t.Fatal("expected warmup NOT to reset proxy idle timer (proxy did not sleep promptly after warmup)")
	}

	updCh := make(chan colab.ProxyInfo, 1)
	var fastOut bytes.Buffer
	var ready2 atomic.Bool
	go func() {
		time.Sleep(60 * time.Millisecond)
		updCh <- colab.ProxyInfo{Model: "m", GPU: "G4", LastTPS: 320.5}
		time.Sleep(60 * time.Millisecond)
		ready2.Store(true)
	}()
	act2, gotInfo := tui.RunDeployedLoop(strings.NewReader("\x03"), &fastOut, colab.ProxyInfo{Model: "m", GPU: "G4", Warming: true}, "", nil, updCh, func() bool { return ready2.Swap(false) })
	if act2 != tui.ActionStop || gotInfo.LastTPS != 320.5 || !strings.Contains(fastOut.String(), "320.5 tok/s") {
		t.Fatalf("live warmup redraw failed: act=%v info=%+v out:\n%s", act2, gotInfo, fastOut.String())
	}
}
