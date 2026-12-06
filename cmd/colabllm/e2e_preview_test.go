package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

func TestE2EPerformancePreviewAutoAndExplicit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{
			"id": "org/Test-27B-GGUF",
			"gguf": {"total": 27000000000},
			"siblings": [
				{"rfilename": "Test-27B-Q3_K_M.gguf", "size": 10000000000},
				{"rfilename": "Test-27B-Q4_K_M.gguf", "size": 14300000000},
				{"rfilename": "Test-27B-Q8_0.gguf", "size": 28000000000}
			]
		}`)
	}))
	defer srv.Close()

	eligible := []string{"G4", "H100", "A100", "L4", "T4"}
	fit, tGPU, qLbl, qBytes, err := hf.ResolveRepoForGPU(context.Background(), srv.Client(), srv.URL, "https://huggingface.co/org/Test-27B-GGUF", "auto", eligible, nil)
	if err != nil || tGPU != "L4" || qLbl != "Q4_K_M" || qBytes != 14_300_000_000 {
		t.Fatalf("auto resolve = (gpu=%q, q=%q, sz=%d, err=%v), want L4 Q4_K_M 14.3GB", tGPU, qLbl, qBytes, err)
	}
	if _, g4GPU, g4Q, g4Sz, err := hf.ResolveRepoForGPU(context.Background(), srv.Client(), srv.URL, "org/Test-27B-GGUF", "G4", eligible, nil); err != nil || g4GPU != "G4" || g4Q != "Q8_0" || g4Sz != 28_000_000_000 {
		t.Fatalf("G4 quant resolve = (%q, %q, %d, %v), want G4 Q8_0 28GB", g4GPU, g4Q, g4Sz, err)
	}
	if _, _, pinQ, pinSz, err := hf.ResolveRepoForGPU(context.Background(), srv.Client(), srv.URL, "org/Test-27B-GGUF:Q3_K_M", "G4", eligible, nil); err != nil || pinQ != "Q3_K_M" || pinSz != 10_000_000_000 {
		t.Fatalf("pinned quant resolve = (%q, %d, %v)", pinQ, pinSz, err)
	}

	est := catalog.EstimatePerf(fit.Model, "auto", eligible, qLbl, qBytes, 0)
	if !est.AutoPicked || est.TargetGPU != "L4" || est.FitGrade != "good" || est.EstTPS < 12 || est.EstTPS > 25 || est.EstTTFT < 0.2 || est.EstTTFT > 1.5 {
		t.Fatalf("unexpected L4 dense estimate: %+v", est)
	}
	moe := catalog.EstimatePerf(catalog.Model{ID: "unsloth/Qwen4-35B-A3B-GGUF", Params: 35_000_000_000, Q4Bytes: 32_000_000_000}, "auto", eligible, "Q4_K_M", 32_000_000_000, 0)
	if moe.TargetGPU != "A100" || moe.EstTPS < 80 {
		t.Fatalf("MoE A100 estimate too low or wrong GPU: %+v", moe)
	}
	off := catalog.EstimatePerf(fit.Model, "T4", eligible, "Q4_K_M", 22_000_000_000, 0)
	if off.FitGrade != "ok" || off.EstTPS >= est.EstTPS || off.EstTTFT <= est.EstTTFT {
		t.Fatalf("T4 offload estimate invalid (%+v vs L4 %+v)", off, est)
	}

	var out, offOut, step3 bytes.Buffer
	sum := tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: eligible}
	tui.RenderModelPreview(&out, sum, est, 0)
	tui.RenderModelPreview(&offOut, sum, off, 0)
	txt := out.String()
	for _, want := range []string{"╭─", "╰─", "Performance preview", "Auto -> L4", "Q4_K_M · 14GB", "VRAM:", "KV free", "Est. Speed:", "First Token:", "Deploy on L4 now", "Pick a different GPU"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("preview missing %q:\n%s", want, txt)
		}
	}
	if !strings.Contains(offOut.String(), "CPU spill") || strings.Contains(txt, "\x1b[2J") {
		t.Fatalf("offload preview or ESC[2J check failed:\n%s", offOut.String())
	}
	tui.RenderDeployed(&step3, colab.ProxyInfo{
		Model: "m", GPU: "L4", BaseURL: "https://127.0.0.1:18100/v1", APIKey: "sk-123",
		CACertPath: "ca.pem", LastTPS: 24.0, TPSHistory: []float64{12.0, 18.5, 24.0},
		Balance: 1000.0, BurnRate: 12.3,
	}, 0, "", "")
	for _, want := range []string{"╭─", "╰─", "▁", "━", "Speed:", "Cost:", "12.3 CU/hr"} {
		if !strings.Contains(step3.String(), want) {
			t.Fatalf("Step 3 visual card missing %q:\n%s", want, step3.String())
		}
	}
	if strings.Contains(step3.String(), "\x1b[2J") {
		t.Fatal("Step 3 emitted forbidden ESC[2J")
	}
	var sink bytes.Buffer
	if act := tui.ConfirmModelPreview(strings.NewReader("\r"), &sink, sum, est); act != tui.PreviewDeploy {
		t.Fatalf("Confirm Enter = %v, want PreviewDeploy", act)
	}
	if act := tui.ConfirmModelPreview(&sliceReader{chunks: []string{"\x1b[B", "\r"}}, &sink, sum, est); act != tui.PreviewPickGPU {
		t.Fatalf("Confirm Down+Enter = %v, want PreviewPickGPU", act)
	}
	if act := tui.ConfirmModelPreview(strings.NewReader("\x1b"), &sink, sum, est); act != tui.PreviewEditModel {
		t.Fatalf("Confirm Esc = %v, want PreviewEditModel", act)
	}
}

type sliceReader struct{ chunks []string }

func (s *sliceReader) Read(p []byte) (int, error) {
	if len(s.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.chunks[0])
	s.chunks = s.chunks[1:]
	return n, nil
}
