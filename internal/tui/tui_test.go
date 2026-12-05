package tui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

type countWriter struct {
	buf    bytes.Buffer
	writes int
}

func (c *countWriter) Write(p []byte) (int, error) {
	c.writes++
	return c.buf.Write(p)
}

func TestDecodeKeyRenderColorAndDeployed(t *testing.T) {
	if k, _ := DecodeKey([]byte("\x1b[A")); k != KeyUp {
		t.Fatal("failed up decode")
	}
	if k, _ := DecodeKey([]byte("\t")); k != KeyTab {
		t.Fatal("failed Tab decode")
	}
	if k, _ := DecodeKey([]byte{0x1b}); k != KeyEsc {
		t.Fatal("failed Esc decode")
	}
	if k, ch := DecodeKey([]byte("q")); k != KeyChar || ch != 'q' {
		t.Fatalf("expected typed 'q', got (%v, %c)", k, ch)
	}

	fits := []catalog.ModelFit{
		{Model: catalog.Model{ID: "unsloth/Qwen3.8-27B-GGUF", Params: 27300000000, Downloads: 8700000}},
		{Model: catalog.Model{ID: "GCSA-AiLab/GLM-5.3-Flash-GGUF", Params: 313300000000, Q4Bytes: 137000000000, Downloads: 49000}},
	}
	sum := ComputeSummary{
		TierLabel:    "Pro+",
		CCU:          &colab.CCUInfo{CurrentBalance: 1050.2},
		EligibleGPUs: []string{"A100", "T4"},
		SelectedGPU:  "A100",
		Specs:        []colab.UnlockedSpec{{Variant: "VARIANT_GPU", Accelerator: "A100", Shapes: []string{"SHAPE_HIGHMEM", "SHAPE_STANDARD"}}},
	}

	var scr1 countWriter
	RenderScreen(&scr1, sum, fits, "", 0, true)
	out1 := scr1.buf.String()
	if scr1.writes != 1 || strings.Contains(out1, "\x1b[2J") {
		t.Fatalf("interactive RenderScreen must use 1 write with zero \\x1b[2J (writes=%d)", scr1.writes)
	}
	for _, want := range []string{"\x1b[?2026h\x1b[H", "\x1b[K", "\x1b[J\x1b[?2026l", "1050.2 CU", "[A100 High-RAM]", "VRAM (fast)", "CPU+GPU offload"} {
		if !strings.Contains(out1, want) {
			t.Fatalf("missing %q in Screen 1:\n%s", want, out1)
		}
	}
	if nextGPU(sum.EligibleGPUs, "A100") != "T4" {
		t.Fatalf("nextGPU failed")
	}

	var scr2 countWriter
	info := colab.ProxyInfo{
		Model: "unsloth/Qwen3.8-27B-GGUF", GPU: "A100", Shape: "SHAPE_HIGHMEM",
		BaseURL: "https://127.0.0.1:18100/v1", APIKey: "sk-colabllm-abc", CACertPath: "/tmp/ca.pem", PQCGroup: "X25519MLKEM768 (PQC)",
	}
	RenderDeployed(&scr2, info, "/home/u/.config/opencode/opencode.json", "export NODE_EXTRA_CA_CERTS='/tmp/ca.pem'")
	out2 := scr2.buf.String()
	if scr2.writes != 1 || strings.Contains(out2, "\x1b[2J") {
		t.Fatalf("RenderDeployed must use 1 write with zero \\x1b[2J (writes=%d)", scr2.writes)
	}
	for _, want := range []string{"\x1b[?2026h\x1b[H", "\x1b[J\x1b[?2026l", "X25519MLKEM768 (PQC)", "ECDSA P-384", "sk-colabllm-abc", "https://127.0.0.1:18100/v1", "OPENCODE CONFIGURED"} {
		if !strings.Contains(out2, want) {
			t.Fatalf("missing %q in Screen 2:\n%s", want, out2)
		}
	}
}
