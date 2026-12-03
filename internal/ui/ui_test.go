package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

func TestCanvasBrailleSine(t *testing.T) {
	c := NewCanvas(24, 4)
	c.DrawAxis()
	c.DrawSine(2.0, 0.2, 0.85)
	lines := c.Lines()
	if len(lines) != 4 {
		t.Fatalf("len(Lines()) = %d, want 4", len(lines))
	}
	nonEmpty := 0
	for r, line := range lines {
		for _, ch := range line {
			if ch < 0x2800 || ch > 0x28FF {
				t.Fatalf("row %d has non-braille rune %U", r, ch)
			}
			if ch != 0x2800 {
				nonEmpty++
			}
		}
	}
	if nonEmpty < 20 {
		t.Fatalf("expected >=20 non-blank Braille cells, got %d", nonEmpty)
	}
}

func assertBoxAligned(t *testing.T, out string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	wantWidth := VisibleLen(lines[0])
	if wantWidth != boxWidth+2 {
		t.Fatalf("top border VisibleLen = %d, want %d", wantWidth, boxWidth+2)
	}
	for i, line := range lines {
		if got := VisibleLen(line); got != wantWidth {
			t.Fatalf("line %d width=%d, want %d: %q", i, got, wantWidth, line)
		}
	}
}

func TestRenderStatusAlignmentAndUntruncated(t *testing.T) {
	codes := []string{"T4", "L4", "A100", "G4"}
	matches := catalog.MatchModels(codes)

	for _, color := range []bool{false, true} {
		var buf bytes.Buffer
		RenderStatus(&buf, StatusView{
			Tier: "SIMULATED", Balance: 200, BurnRate: -1,
			EligibleCodes: codes, Matches: matches, Color: color,
		})
		out := buf.String()
		if !color && strings.Contains(out, "\x1b") {
			t.Fatalf("plain mode emitted ANSI escape sequence")
		}
		if !strings.Contains(out, "deepseek-r1-distill-32b-q4") || !strings.Contains(out, "Maya+DF2") {
			t.Fatalf("expected untruncated model ID and runner: %s", out)
		}
		if !strings.Contains(out, "BEST GPU · G4") || !strings.Contains(out, "96 GB VRAM · 176 GB RAM") {
			t.Fatalf("expected G4 summary and memory lines: %s", out)
		}
		assertBoxAligned(t, out)
	}
}

func TestRenderStatusIdleFlatline(t *testing.T) {
	var buf bytes.Buffer
	RenderStatus(&buf, StatusView{Tier: "SIMULATED", Balance: 0, BurnRate: -1, Color: false})
	out := buf.String()
	if !strings.Contains(out, "NO GPU") {
		t.Fatalf("expected NO GPU header: %s", out)
	}
	assertBoxAligned(t, out)
}

func TestRenderUsageAlignment(t *testing.T) {
	for _, color := range []bool{false, true} {
		var buf bytes.Buffer
		RenderUsage(&buf, "v0.2.0", color)
		assertBoxAligned(t, buf.String())
	}
}

func TestRenderAuthHintDoctorAndSnippet(t *testing.T) {
	var authBuf bytes.Buffer
	RenderAuthHint(&authBuf, false)
	assertBoxAligned(t, authBuf.String())

	var doc bytes.Buffer
	RenderDoctor(&doc, []CheckItem{
		{Name: "LOGIN", Status: "WARN", Detail: "not signed in yet", Fix: "run: colabllm login"},
		{Name: "PORT 18100", Status: "OK", Detail: "127.0.0.1:18100 available"},
	}, false)
	assertBoxAligned(t, doc.String())
	if !strings.Contains(doc.String(), "FIX: run: colabllm login") {
		t.Fatalf("doctor output missing fix hint: %s", doc.String())
	}

	var snip bytes.Buffer
	RenderSnippet(&snip, "glm-5.3-flash-2.51bpw", "CLAUDE CODE", []string{"export ANTHROPIC_BASE_URL=http://127.0.0.1:18100"}, false)
	if strings.Contains(snip.String(), "│ export") {
		t.Fatalf("snippet command lines should not have │ borders: %s", snip.String())
	}
	if !strings.Contains(snip.String(), "export ANTHROPIC_BASE_URL=http://127.0.0.1:18100") {
		t.Fatalf("snippet output missing URL: %s", snip.String())
	}
}
