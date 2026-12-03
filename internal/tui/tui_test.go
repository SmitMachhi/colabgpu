package tui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

func TestDecodeKeyRenderAndCycleGPU(t *testing.T) {
	if DecodeKey([]byte("\x1b[A")) != KeyUp || DecodeKey([]byte("\x1b[B")) != KeyDown ||
		DecodeKey([]byte("\x1b[D")) != KeyLeft || DecodeKey([]byte("\x1b[C")) != KeyRight {
		t.Fatal("failed 4-way arrow decoding")
	}
	if DecodeKey([]byte("\r")) != KeyEnter || DecodeKey([]byte("/")) != KeySlash || DecodeKey([]byte("q")) != KeyQuit {
		t.Fatal("failed key decoding")
	}
	fits := []catalog.ModelFit{
		{
			Model:       catalog.Model{ID: "unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF", Params: 30532122624, Downloads: 4900000, Likes: 620},
			BestGPU:     "G4",
			MeasuredTPS: 115.2,
		},
		{
			Model:   catalog.Model{ID: "ornith-ai/Ornith-1.5-9B-GGUF", Params: 9197093888, Downloads: 820000, Likes: 40},
			BestGPU: "G4",
		},
	}
	sum := ComputeSummary{
		RawTier:      "SUBSCRIPTION_TIER_PRO_PLUS",
		CCU:          &colab.CCUInfo{CurrentBalance: 1050.23, ConsumptionRateHourly: 0},
		EligibleGPUs: []string{"G4", "H100", "T4"},
		Specs: []colab.UnlockedSpec{
			{Variant: "VARIANT_GPU", Accelerator: "A100", Shapes: []string{"SHAPE_HIGHMEM", "SHAPE_STANDARD"}},
			{Variant: "VARIANT_TPU", Accelerator: "V5E1", Shapes: []string{"SHAPE_STANDARD"}},
		},
	}

	var tuiBuf bytes.Buffer
	RenderScreen(&tuiBuf, sum, fits, 0, true)
	s := tuiBuf.String()
	for _, want := range []string{"SUBSCRIPTION_TIER_PRO_PLUS", "1050.23 CU", "VARIANT_GPU", "SHAPE_HIGHMEM, SHAPE_STANDARD", "VARIANT_TPU", "30.5B", "4.9M", "115.2 tok/s", "Left/Right: GPU"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in RenderScreen:\n%s", want, s)
		}
	}

	bench := map[string]float64{"unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF@H100": 140.0}
	switched := cycleGPU(fits[0], sum.EligibleGPUs, bench, 1)
	if switched.BestGPU != "H100" || switched.MeasuredTPS != 140.0 {
		t.Fatalf("unexpected cycleGPU: %+v", switched)
	}

	var lsBuf bytes.Buffer
	RenderScreen(&lsBuf, sum, fits, 0, false)
	lsOut := lsBuf.String()
	if strings.Contains(lsOut, "Left/Right: GPU") || !strings.Contains(lsOut, `Run "colabllm"`) {
		t.Fatalf("unexpected static ls RenderScreen:\n%q", lsOut)
	}
}
