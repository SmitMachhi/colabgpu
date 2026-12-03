package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

func TestRenderTilesAlignment(t *testing.T) {
	for _, color := range []bool{false, true} {
		var buf bytes.Buffer
		p := NewPalette(color)
		RenderTiles(&buf, p, []Tile{
			{p.Cyan, "YOUR PLAN", "Google AI Pro", "200 CU / mo"},
			{p.Amber, "UNITS LEFT", "200.0 CU", "included"},
			{p.Mint, "BEST GPU", "RTX PRO 6000", "G4 · 96 GB"},
			{p.Orange, "RUN TIME", "19.9 hrs", "102 tok/s max"},
		})
		lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		if len(lines) != 5 {
			t.Fatalf("expected 5 tile rows, got %d", len(lines))
		}
		for i, line := range lines {
			if got := VisibleLen(line); got != contentWidth+2 {
				t.Fatalf("color=%v row %d width=%d, want %d: %q", color, i, got, contentWidth+2, line)
			}
		}
	}
}

func TestRenderStatusStrongestFirstAndPlain(t *testing.T) {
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
		if strings.Contains(out, "COST") {
			t.Fatalf("status output should not mention COST:\n%s", out)
		}
		for _, want := range []string{
			"YOUR PLAN", "Google AI Pro", "200 CU / mo",
			"UNITS LEFT", "included", "BEST GPU", "RUN TIME",
			"INCLUDED GPUS", "UNITS/HR",
			"glm-5.3-flash-2.51bpw", "deepseek-r1-distill-32b-q4", "colabllm snippet",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("status output missing %q:\n%s", want, out)
			}
		}
		if !color && (!strings.Contains(out, "▸ glm-5.3-flash-2.51bpw") || !strings.Contains(out, "NEXT  colabllm snippet")) {
			t.Fatalf("expected top pick and next hint:\n%s", out)
		}
		if strings.Index(out, "G4    RTX PRO 6000") > strings.Index(out, "T4    Tesla T4") {
			t.Fatalf("expected G4 listed before T4:\n%s", out)
		}
	}
}

func TestRenderStatusIdle(t *testing.T) {
	var buf bytes.Buffer
	RenderStatus(&buf, StatusView{Tier: "FREE", Balance: 0, BurnRate: -1, Color: false})
	out := buf.String()
	if !strings.Contains(out, "Colab Free") || !strings.Contains(out, "NONE") || !strings.Contains(out, "No GPUs found on this account.") {
		t.Fatalf("unexpected idle status output:\n%s", out)
	}
}

func TestRenderPanels(t *testing.T) {
	var usage, authBuf, doc, snip bytes.Buffer
	RenderUsage(&usage, "v0.2.0", false)
	if !strings.Contains(usage.String(), "COLABLLM v0.2.0") {
		t.Fatalf("usage missing header: %s", usage.String())
	}

	RenderAuthHint(&authBuf, false)
	if !strings.Contains(authBuf.String(), "colabllm login") {
		t.Fatalf("auth hint missing login command: %s", authBuf.String())
	}

	RenderDoctor(&doc, []CheckItem{
		{Name: "LOGIN", Status: "WARN", Detail: "not signed in yet", Fix: "run: colabllm login"},
		{Name: "PORT 18100", Status: "OK", Detail: "127.0.0.1:18100 available"},
	}, false)
	if !strings.Contains(doc.String(), "FIX: run: colabllm login") {
		t.Fatalf("doctor missing fix hint: %s", doc.String())
	}

	RenderSnippet(&snip, "glm-5.3-flash-2.51bpw", "CLAUDE CODE", []string{"export ANTHROPIC_BASE_URL=http://127.0.0.1:18100"}, false)
	if strings.Contains(snip.String(), "│") {
		t.Fatalf("snippet should not have │ walls: %s", snip.String())
	}
	if !strings.Contains(snip.String(), "export ANTHROPIC_BASE_URL=http://127.0.0.1:18100") {
		t.Fatalf("snippet missing URL: %s", snip.String())
	}
}
