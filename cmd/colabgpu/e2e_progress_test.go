package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/infer"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2EProgressTelemetryAndTUIStates(t *testing.T) {
	lines := []string{
		`[colabgpu:progress] {"stage":"hardware","gpu":"Tesla T4","vram_gb":16.1,"ram_gb":53.2,"disk_gb":253.0}`,
		`[colabgpu:progress] {"stage":"select","file":"m-q4.gguf","total":1066227232,"of":1}`,
		`[colabgpu:progress] {"stage":"download","file":"m-q4.gguf","done":533113616,"total":1066227232,"bps":100000000,"idx":1,"of":1}`,
		`[colabgpu:progress] {"stage":"load","detail":"Loading model weights into GPU..."}`,
	}
	for _, l := range lines {
		ev, ok := colab.ParseProgressLine(l)
		if !ok || ev.Stage == "" {
			t.Fatalf("ParseProgressLine failed on %q", l)
		}
		if colab.FormatEventLine(ev) == "" {
			t.Fatalf("FormatEventLine empty for %+v", ev)
		}
	}

	var loadOut bytes.Buffer
	tui.RenderLoading(&loadOut, "Connecting to Google Colab", "Checking live GPU stock...", 2)
	sLoad := loadOut.String()
	if !strings.Contains(sLoad, "\x1b[?2026h\x1b[H") || strings.Contains(sLoad, "\x1b[2J") || !strings.Contains(sLoad, "━━━━") {
		t.Fatalf("RenderLoading bad frame: %q", sLoad)
	}

	var depOut bytes.Buffer
	tui.RenderDeploy(&depOut, tui.DeployView{
		Model: "Qwen/Qwen2.5-1.5B-Instruct-GGUF", GPU: "T4", Shape: "SHAPE_HIGHMEM",
		StartedAt: time.Now().Add(-15 * time.Second), Step: 3,
		VMHW: "VM: Tesla T4 · 16.1 GB VRAM · 53.2 GB RAM · 253.0 GB free",
		File: "m-q4.gguf", FileIdx: 1, FileTotal: 1,
		Done: 533113616, Total: 1066227232, BPS: 100_000_000, Tick: 3,
	})
	sDep := depOut.String()
	for _, want := range []string{"\x1b[?2026h\x1b[H", "50%", "100 MB/s", "ETA 00:05", "Download GGUF weights", "Esc / Ctrl+C"} {
		if !strings.Contains(sDep, want) {
			t.Fatalf("RenderDeploy missing %q in:\n%s", want, sDep)
		}
	}
	if strings.Contains(sDep, "\x1b[2J") {
		t.Fatal("RenderDeploy emitted forbidden clear screen")
	}

	sum := tui.ComputeSummary{
		TierLabel: "Pro+", CCU: &colab.CCUInfo{CurrentBalance: 1050.2, ConsumptionRateHourly: 12.5},
		EligibleGPUs: []string{"G4", "H100", "A100", "L4", "T4"}, SelectedGPU: "auto",
	}
	var gOut, mOut bytes.Buffer
	tui.RenderStepGPU(&gOut, sum, 0, "", map[string]bool{"H100": true})
	if !strings.Contains(gOut.String(), "Auto (best available GPU)") || !strings.Contains(gOut.String(), "12.5/hr") || !strings.Contains(gOut.String(), "T4 ") {
		t.Fatalf("Step 1 must show Auto, burn rate, and all available GPUs; got:\n%s", gOut.String())
	}
	tui.RenderStepModel(&mOut, sum, []catalog.ModelFit{{Model: catalog.Model{ID: "org/gated-gguf", Q4Bytes: 14_000_000_000, Gated: true}}}, "", "", 0)
	if !strings.Contains(mOut.String(), "[gated]") || !strings.Contains(mOut.String(), "Auto (best available GPU)") {
		t.Fatalf("Step 2 missing [gated] or Auto header:\n%s", mOut.String())
	}

	_, bootCmd := colab.BuildBootCommand("unsloth/Qwen3.8-27B-GGUF", "hf_abc", 0)
	wrapped := colab.WrapBootShell(bootCmd)
	if strings.Contains(wrapped, `"'unsloth/`) || !strings.Contains(decodeBootPy(t, wrapped), `"repo":"unsloth/Qwen3.8-27B-GGUF"`) || !strings.Contains(wrapped, `HF_TOKEN='hf_abc'`) {
		t.Fatalf("WrapBootShell corrupted shell quotes:\n%s", wrapped)
	}
}

func TestE2ETPSMeterAndReasoningSplit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		time.Sleep(20 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think...\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello!\"}}],\"timings\":{\"predicted_n\":16,\"predicted_per_second\":16.8}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var out bytes.Buffer
	st, err := infer.ChatStreamStats(context.Background(), srv.Client(), srv.URL, "", "m", "hi", &out, true)
	if err != nil {
		t.Fatalf("ChatStreamStats: %v", err)
	}
	if !strings.Contains(out.String(), "\x1b[2mthink...\x1b[0m\n\nHello!") {
		t.Fatalf("unexpected styled stream output: %q", out.String())
	}
	if st.Tokens != 16 || st.TPS != 16.8 || st.TTFT <= 0 {
		t.Fatalf("unexpected StreamStats: %+v", st)
	}
	meter := tui.FormatTPSMeter(st)
	if !strings.Contains(meter, "16.8 tok/s") || !strings.Contains(meter, "16 tok") || !strings.Contains(meter, "TTFT") {
		t.Fatalf("bad FormatTPSMeter: %q", meter)
	}
	var step3 bytes.Buffer
	tui.RenderDeployed(&step3, colab.ProxyInfo{Model: "m", GPU: "L4", LastTPS: 16.8, BaseURL: "https://127.0.0.1:18100/v1"}, 0, "", "")
	if !strings.Contains(step3.String(), "Speed:") || !strings.Contains(step3.String(), "16.8 tok/s") {
		t.Fatalf("Step 3 missing Speed bar:\n%s", step3.String())
	}
}

func TestE2EAnimationsAndOptimisticUI(t *testing.T) {
	var step1 bytes.Buffer
	tui.RenderStepGPULoading(&step1, 4)
	s1 := step1.String()
	for _, want := range []string{"\x1b[?2026h\x1b[H", "Step 1 of 3", "Auto (best available GPU)", "━━━━"} {
		if !strings.Contains(s1, want) {
			t.Fatalf("RenderStepGPULoading missing %q:\n%s", want, s1)
		}
	}
	if strings.Contains(s1, "\x1b[2J") {
		t.Fatal("RenderStepGPULoading emitted forbidden ESC[2J")
	}

	var indDep bytes.Buffer
	tui.RenderDeploy(&indDep, tui.DeployView{Model: "m", GPU: "auto", StartedAt: time.Now(), Step: 1, Tick: 5})
	if !strings.Contains(indDep.String(), "●") || !strings.Contains(indDep.String(), "━━━━") || strings.Contains(indDep.String(), "\x1b[2J") {
		t.Fatalf("indeterminate RenderDeploy bad comet frame:\n%s", indDep.String())
	}

	var okOut bytes.Buffer
	if err := tui.RunTaskAnimated(context.Background(), &okOut, "Warmup", func(set func(string)) error {
		set("working")
		return nil
	}); err != nil || !strings.Contains(okOut.String(), "✓") {
		t.Fatalf("RunTaskAnimated ok failed: (%v, %q)", err, okOut.String())
	}

	var errOut bytes.Buffer
	wantErr := errors.New("boom")
	if err := tui.RunTaskAnimated(context.Background(), &errOut, "Warmup", func(func(string)) error {
		return wantErr
	}); !errors.Is(err, wantErr) || !strings.Contains(errOut.String(), "✗") {
		t.Fatalf("RunTaskAnimated err failed: (%v, %q)", err, errOut.String())
	}
}
