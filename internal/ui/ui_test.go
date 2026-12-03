package ui

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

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

func TestRenderStatusAlignmentAndPlain(t *testing.T) {
	codes := []string{"T4", "G4"}
	matches := catalog.MatchModels(codes)

	for _, color := range []bool{false, true} {
		var buf bytes.Buffer
		RenderStatus(&buf, StatusView{
			Tier:          "SIMULATED",
			Balance:       200,
			BurnRate:      -1,
			Assignments:   0,
			EligibleCodes: codes,
			Matches:       matches,
			Color:         color,
		})
		out := buf.String()
		if !color && strings.Contains(out, "\x1b") {
			t.Fatalf("plain mode emitted ANSI escape sequence")
		}
		if !strings.Contains(out, "glm-5.3-flash-2.51bpw") || !strings.Contains(out, "G4") {
			t.Fatalf("status output missing expected model/GPU: %s", out)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		wantWidth := VisibleLen(lines[0])
		if wantWidth != boxWidth+2 {
			t.Fatalf("top border VisibleLen = %d, want %d", wantWidth, boxWidth+2)
		}
		for i, line := range lines {
			if got := VisibleLen(line); got != wantWidth {
				t.Fatalf("color=%v line %d width=%d, want %d: %q", color, i, got, wantWidth, line)
			}
		}
	}
}

func TestRenderDoctorAndSnippet(t *testing.T) {
	var doc bytes.Buffer
	RenderDoctor(&doc, []CheckItem{
		{Name: "AUTH", Status: "WARN", Detail: "not signed in", Fix: "colabllm login"},
		{Name: "PORT", Status: "OK", Detail: "127.0.0.1:18100 free"},
	}, false)
	if !strings.Contains(doc.String(), "FIX: colabllm login") {
		t.Fatalf("doctor output missing fix hint: %s", doc.String())
	}

	var snip bytes.Buffer
	RenderSnippet(&snip, "glm-5.3-flash-2.51bpw", "CLAUDE CODE", []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:18100"}, false)
	if !strings.Contains(snip.String(), "ANTHROPIC_BASE_URL=http://127.0.0.1:18100") {
		t.Fatalf("snippet output missing URL: %s", snip.String())
	}
}

func TestAnimateWaveStatic(t *testing.T) {
	var buf bytes.Buffer
	if err := AnimateWave(context.Background(), &buf, false, 24, 50*time.Millisecond); err != nil {
		t.Fatalf("AnimateWave plain failed: %v", err)
	}
	if !strings.Contains(buf.String(), "OSC // SINE") {
		t.Fatalf("AnimateWave missing header: %s", buf.String())
	}
}
