package tui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

func TestDecodeKeyRenderAndCycleGPU(t *testing.T) {
	if DecodeKey([]byte("\x1b[A")) != KeyUp || DecodeKey([]byte("\x1b[B")) != KeyDown ||
		DecodeKey([]byte("\x1b[D")) != KeyLeft || DecodeKey([]byte("\x1b[C")) != KeyRight {
		t.Fatal("failed 4-way arrow decoding")
	}
	if DecodeKey([]byte("\r")) != KeyEnter || DecodeKey([]byte("/")) != KeySlash || DecodeKey([]byte("q")) != KeyQuit {
		t.Fatal("failed key decoding")
	}
	fits := catalog.MatchModels([]string{"G4", "L4", "T4"}, map[string]float64{"qwen3-coder-30b@G4": 115})
	fits[0].Model.Downloads = 4900000
	sum := ComputeSummary{
		PlanName: "Google AI Ultra / Colab Pro+", RawTier: "SUBSCRIPTION_TIER_PRO_PLUS",
		Badge: "[LIVE]", AllowanceCU: 500, EligibleCodes: []string{"G4", "L4", "T4"},
		GPUs: []GPUView{{GPU: fits[0].BestGPU, Shapes: []string{"Standard", "High-RAM"}, HoursEst: 50}},
		TPUs: []string{"V5E1", "V6E1"}, ModelSource: "live Hugging Face GGUF",
	}

	var tuiBuf bytes.Buffer
	RenderScreen(&tuiBuf, sum, fits, 0, true)
	s := tuiBuf.String()
	for _, want := range []string{"SUBSCRIPTION_TIER_PRO_PLUS", "~500 CU/mo", "Std + High-RAM", "V5E1, V6E1", "4.9M", "115 tok/s", "Left/Right: GPU"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in RenderScreen:\n%s", want, s)
		}
	}

	switched := cycleGPU(fits[0], sum.EligibleCodes, nil, 1)
	if switched.BestGPU.Code == fits[0].BestGPU.Code {
		t.Fatalf("cycleGPU did not switch from %s", fits[0].BestGPU.Code)
	}

	var lsBuf bytes.Buffer
	RenderScreen(&lsBuf, sum, fits, 0, false)
	lsOut := lsBuf.String()
	if strings.Contains(lsOut, "Left/Right: GPU") || !strings.Contains(lsOut, `Run "colabllm"`) {
		t.Fatalf("unexpected static ls RenderScreen:\n%q", lsOut)
	}
}
