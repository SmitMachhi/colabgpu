package tui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

func TestDecodeKeyAndRenderPicker(t *testing.T) {
	if DecodeKey([]byte("\x1b[A")) != KeyUp || DecodeKey([]byte("\x1b[B")) != KeyDown {
		t.Fatal("failed arrow decoding")
	}
	if DecodeKey([]byte("\r")) != KeyEnter || DecodeKey([]byte("/")) != KeySlash || DecodeKey([]byte("q")) != KeyQuit {
		t.Fatal("failed key decoding")
	}
	var out bytes.Buffer
	fits := catalog.MatchModels([]string{"G4", "T4"}, map[string]float64{"qwen3-coder-30b@G4": 115})
	RenderPicker(&out, "Google AI Ultra / Colab Pro+", []string{"G4", "T4"}, nil, fits, 0, false)
	s := out.String()
	if !strings.Contains(s, "Google AI Ultra / Colab Pro+") || !strings.Contains(s, "> Qwen3 Coder 30B") || !strings.Contains(s, "115 tok/s") {
		t.Fatalf("unexpected RenderPicker output:\n%s", s)
	}
}
