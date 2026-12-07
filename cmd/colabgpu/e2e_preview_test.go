package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/tui"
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
	if got := catalog.ChipDisplayName("G4"); got != "RTX PRO 6000" {
		t.Fatalf("ChipDisplayName(G4) = %q, want RTX PRO 6000", got)
	}
	for _, alias := range []string{"rtx6000", "RTX PRO 6000"} {
		if got, err := catalog.RouteGPU(alias, eligible); err != nil || got != "G4" {
			t.Fatalf("RouteGPU(%q) = (%q, %v), want G4", alias, got, err)
		}
	}
	var gpuListOut, g4PreviewOut bytes.Buffer
	tui.RenderStepGPU(&gpuListOut, tui.ComputeSummary{EligibleGPUs: eligible}, 0, "", nil)
	if !strings.Contains(gpuListOut.String(), "RTX PRO 6000") {
		t.Fatalf("Step 1 missing RTX PRO 6000:\n%s", gpuListOut.String())
	}
	tui.RenderModelPreview(&g4PreviewOut, tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: eligible}, catalog.PerfEstimate{ModelID: "m", TargetGPU: "G4", AutoPicked: true, VRAMGB: 96, Quant: "Q8_0", ModelBytes: 28_000_000_000}, 0)
	if !strings.Contains(g4PreviewOut.String(), "Auto -> RTX PRO 6000 (96 GB)") || !strings.Contains(g4PreviewOut.String(), "Deploy on RTX PRO 6000 now") {
		t.Fatalf("G4 preview missing RTX PRO 6000:\n%s", g4PreviewOut.String())
	}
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
	if !est.AutoPicked || est.TargetGPU != "L4" || est.FitGrade != "good" {
		t.Fatalf("unexpected L4 hardware fit: %+v", est)
	}
	moe := catalog.EstimatePerf(catalog.Model{ID: "unsloth/Qwen4-35B-A3B-GGUF", Params: 35_000_000_000, Q4Bytes: 32_000_000_000}, "auto", eligible, "Q4_K_M", 32_000_000_000, 0)
	if moe.TargetGPU != "A100" {
		t.Fatalf("MoE A100 fit wrong GPU: %+v", moe)
	}
	off := catalog.EstimatePerf(fit.Model, "T4", eligible, "Q4_K_M", 22_000_000_000, 0)
	if off.FitGrade != "ok" {
		t.Fatalf("T4 offload fit invalid (%+v)", off)
	}

	var out, offOut, measuredOut, step3 bytes.Buffer
	sum := tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: eligible}
	tui.RenderModelPreview(&out, sum, est, 0)
	tui.RenderModelPreview(&offOut, sum, off, 0)
	measured := catalog.EstimatePerf(fit.Model, "auto", eligible, qLbl, qBytes, 42.5)
	tui.RenderModelPreview(&measuredOut, sum, measured, 0)
	txt := out.String()
	for _, want := range []string{"╭─", "╰─", "Hardware fit", "Auto -> L4", "Q4_K_M · 14GB", "VRAM:", "KV free", "Context:", "Auto (highly recommended)", "fits largest safe window in VRAM", "Change context size (Auto)", "Deploy on L4 now", "Pick a different GPU"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("preview missing %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "Est. Speed:") || strings.Contains(txt, "First Token:") {
		t.Fatalf("preview must not show hardcoded speed/TTFT guesses:\n%s", txt)
	}
	if !strings.Contains(measuredOut.String(), "Speed:") || !strings.Contains(measuredOut.String(), "(measured)") {
		t.Fatalf("measured preview missing Speed/(measured):\n%s", measuredOut.String())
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
	var ctxOut, warnOut bytes.Buffer
	tui.RenderContextPicker(&ctxOut, est, 0)
	for _, want := range []string{"Auto (highly recommended)", "8K", "32K", "64K", "128K", "too big for L4", "won't load"} {
		if !strings.Contains(ctxOut.String(), want) {
			t.Fatalf("RenderContextPicker missing %q:\n%s", want, ctxOut.String())
		}
	}
	if strings.Contains(ctxOut.String(), "\x1b[2J") {
		t.Fatal("RenderContextPicker emitted forbidden ESC[2J")
	}
	tui.RenderModelPreviewCtx(&warnOut, sum, est, 2, 131072)
	if !strings.Contains(warnOut.String(), "too big for L4") || !strings.Contains(warnOut.String(), "131072 tokens") {
		t.Fatalf("oversized fixed context warning missing:\n%s", warnOut.String())
	}
	if chosen, quit := tui.PickContextSize(strings.NewReader("\x1b"), &sink, est, 65536); quit || chosen != 65536 {
		t.Fatalf("PickContextSize Esc = (%d, %v), want (65536, false)", chosen, quit)
	}
	act, chosenCtx := tui.ConfirmModelPreviewChoice(&sliceReader{chunks: []string{"\x1b[B", "\x1b[B", "\r", "\x1b[B", "\x1b[B", "\r", "\x1b[A", "\x1b[A", "\r"}}, &sink, sum, est, 0)
	if act != tui.PreviewDeploy || chosenCtx != 32768 {
		t.Fatalf("ConfirmModelPreviewChoice = (%v, %d), want (PreviewDeploy, 32768)", act, chosenCtx)
	}
	if _, fixedCmd := colab.BuildBootCommand("org/m", "", 32768); !strings.Contains(fixedCmd, " 32768 8000 fixed") {
		t.Fatalf("fixed BuildBootCommand mismatch: %s", fixedCmd)
	}
	if _, autoCmd := colab.BuildBootCommand("org/m", "", 0); !strings.Contains(autoCmd, " 131072 8000") || strings.Contains(autoCmd, " fixed") {
		t.Fatalf("auto BuildBootCommand mismatch: %s", autoCmd)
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
