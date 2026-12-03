package tui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

func TestDecodeKeyAndRenderScreen(t *testing.T) {
	if DecodeKey([]byte("\x1b[A")) != KeyUp || DecodeKey([]byte("\x1b[B")) != KeyDown {
		t.Fatal("failed arrow decoding")
	}
	if DecodeKey([]byte("\r")) != KeyEnter || DecodeKey([]byte("/")) != KeySlash || DecodeKey([]byte("q")) != KeyQuit {
		t.Fatal("failed key decoding")
	}
	fits := catalog.MatchModels([]string{"G4", "T4"}, map[string]float64{"qwen3-coder-30b@G4": 115})

	var tuiBuf bytes.Buffer
	RenderScreen(&tuiBuf, "Google AI Ultra / Colab Pro+", "[LIVE]", []string{"G4", "T4"}, nil, fits, 0, true)
	s := tuiBuf.String()
	if !strings.Contains(s, "[LIVE]") || !strings.Contains(s, "Qwen3 Coder 30B") || !strings.Contains(s, "115 tok/s") || !strings.Contains(s, "[Up/Down: move") {
		t.Fatalf("unexpected interactive RenderScreen:\n%s", s)
	}

	var lsBuf bytes.Buffer
	RenderScreen(&lsBuf, "Google AI Ultra / Colab Pro+", "[LIVE]", []string{"G4", "T4"}, nil, fits, 0, false)
	lsOut := lsBuf.String()
	if !strings.Contains(lsOut, "[LIVE]") || strings.Contains(lsOut, "[Up/Down: move") || !strings.Contains(lsOut, `Run "colabllm"`) || !strings.HasSuffix(lsOut, "\n") {
		t.Fatalf("unexpected static ls RenderScreen:\n%q", lsOut)
	}
}
