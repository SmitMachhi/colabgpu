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

func TestThreeStepWizardAndSingleWriteFrames(t *testing.T) {
	if k, _ := DecodeKey([]byte("\x1b[A")); k != KeyUp {
		t.Fatal("failed up decode")
	}
	if k, _ := DecodeKey([]byte("\x1b[D")); k != KeyLeft {
		t.Fatal("failed left decode")
	}
	if k, _ := DecodeKey([]byte{0x1b}); k != KeyEsc {
		t.Fatal("failed Esc decode")
	}
	if k, ch := DecodeKey([]byte("q")); k != KeyChar || ch != 'q' {
		t.Fatalf("expected typed 'q', got (%v, %c)", k, ch)
	}

	sum := ComputeSummary{
		TierLabel:    "Pro+",
		CCU:          &colab.CCUInfo{CurrentBalance: 1050.2},
		EligibleGPUs: []string{"A100", "T4"},
		SelectedGPU:  "A100",
		Specs:        []colab.UnlockedSpec{{Variant: "VARIANT_GPU", Accelerator: "A100", Shapes: []string{"SHAPE_HIGHMEM", "SHAPE_STANDARD"}}},
	}

	var w1 countWriter
	RenderStepGPU(&w1, sum, 0)
	s1 := w1.buf.String()
	if w1.writes != 1 || strings.Contains(s1, "\x1b[2J") || !strings.Contains(s1, "Step 1 of 3") || !strings.Contains(s1, "A100 High-RAM") {
		t.Fatalf("unexpected Step 1 output (writes=%d):\n%s", w1.writes, s1)
	}

	var fits []catalog.ModelFit
	for i := 0; i < 8; i++ {
		fits = append(fits, catalog.ModelFit{Model: catalog.Model{ID: "org/Model-" + string(rune('A'+i)), Params: 27300000000}})
	}
	var w2 countWriter
	RenderStepModel(&w2, sum, fits, "", 0)
	s2 := w2.buf.String()
	if w2.writes != 1 || strings.Contains(s2, "\x1b[2J") || !strings.Contains(s2, "Step 2 of 3") || strings.Contains(s2, "org/Model-F") {
		t.Fatalf("Step 2 must cap visible models to 5 with single write:\n%s", s2)
	}

	var w3 countWriter
	info := colab.ProxyInfo{
		Model: "org/Model-A", GPU: "A100", BaseURL: "https://127.0.0.1:18100/v1",
		APIKey: "sk-colabllm-abc", CACertPath: "/tmp/ca.pem", PQCGroup: "X25519MLKEM768 (PQC)",
	}
	RenderDeployed(&w3, info, 0, "/tmp/opencode.json", "export NODE_EXTRA_CA_CERTS='/tmp/ca.pem'")
	s3 := w3.buf.String()
	if w3.writes != 1 || strings.Contains(s3, "\x1b[2J") || !strings.Contains(s3, "Step 3 of 3") || !strings.Contains(s3, "Connect OpenCode") {
		t.Fatalf("unexpected Step 3 output:\n%s", s3)
	}
}
