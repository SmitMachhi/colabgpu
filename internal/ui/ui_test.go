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
		p := newPalette(color)
		renderTiles(&buf, p, []tile{
			{p.Cyan, "YOUR PLAN", "Preview", "offline sim"},
			{p.Amber, "UNITS LEFT", "200.0 CU", "simulated"},
			{p.Mint, "BEST GPU", "RTX PRO 6000", "G4 · 96 GB"},
			{p.Orange, "RUN TIME", "19.9 hrs", "102 tok/s max"},
		})
		lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		if len(lines) != 5 {
			t.Fatalf("expected 5 tile rows, got %d", len(lines))
		}
		for i, line := range lines {
			if got := visibleLen(line); got != contentWidth+2 {
				t.Fatalf("color=%v row %d width=%d, want %d: %q", color, i, got, contentWidth+2, line)
			}
		}
	}
}

func TestRenderStatusStrongestFirstAndHF(t *testing.T) {
	codes := []string{"T4", "L4", "A100", "G4"}
	matches := catalog.MatchModels(codes)

	for _, color := range []bool{false, true} {
		var buf bytes.Buffer
		RenderStatus(&buf, StatusView{
			Tier: "SIMULATED", Balance: 200,
			EligibleCodes: codes, Matches: matches,
			ShowHF: true,
			HFRows: []HFModelRow{{ID: "prism-ml/Ternary-27B-GGUF", GPU: "T4", Size: "9.0 GB", Format: "GGUF", Fit: "GPU", EstTPS: 24}},
			Color:  color,
		})
		out := buf.String()
		if !color && strings.Contains(out, "\x1b") {
			t.Fatalf("plain mode emitted ANSI escape sequence")
		}
		if strings.Contains(out, "COST") {
			t.Fatalf("status output should not mention COST:\n%s", out)
		}
		for _, want := range []string{
			"YOUR PLAN", "Preview", "offline sim",
			"UNITS LEFT", "simulated", "BEST GPU", "RUN TIME",
			"INCLUDED GPUS", "UNITS/HR",
			"glm-5.3-flash-2.51bpw", "deepseek-r1-distill-32b-q4",
			"HUGGING FACE", "EST SPEED", "~ 24 tok/s", "prism-ml/Ternary-27B-GGUF",
			"colabllm run glm-5.3-flash-2.51bpw --dry-run",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("status output missing %q:\n%s", want, out)
			}
		}
		if !color && !strings.Contains(out, "NEXT  colabllm run glm-5.3-flash-2.51bpw --dry-run") {
			t.Fatalf("expected plain NEXT footer:\n%s", out)
		}
		if strings.Index(out, "HUGGING FACE") > strings.Index(out, "NEXT") {
			t.Fatalf("expected HUGGING FACE rendered before NEXT footer:\n%s", out)
		}
		if strings.Index(out, "G4    RTX PRO 6000") > strings.Index(out, "T4    Tesla T4") {
			t.Fatalf("expected G4 listed before T4:\n%s", out)
		}
	}
}

func TestRenderStatusIdleAndUnknownGPU(t *testing.T) {
	var buf bytes.Buffer
	RenderStatus(&buf, StatusView{Tier: "FREE", Balance: 0, Color: false})
	out := buf.String()
	if !strings.Contains(out, "Colab Free") || !strings.Contains(out, "NONE") || !strings.Contains(out, "No GPUs found on this account.") {
		t.Fatalf("unexpected idle status output:\n%s", out)
	}

	var unk bytes.Buffer
	RenderStatus(&unk, StatusView{Tier: "SIMULATED", Balance: 0, EligibleCodes: []string{"RTX4090"}, Color: false})
	if strings.Contains(unk.String(), "UNITS/HR") || !strings.Contains(unk.String(), "valid: T4, L4, A100, H100, G4") {
		t.Fatalf("unexpected unknown GPU output:\n%s", unk.String())
	}

	if got := trimStr("αβγδεζηθ", 5); got != "αβγδ…" {
		t.Fatalf("UTF-8 trimStr got %q, want %q", got, "αβγδ…")
	}
}

func TestRenderPanels(t *testing.T) {
	var usage, authBuf, loginBuf, runBuf, doc, snip bytes.Buffer
	RenderUsage(&usage, "v0.1.0", false)
	if !strings.Contains(usage.String(), "COLABLLM v0.1.0") {
		t.Fatalf("usage missing header: %s", usage.String())
	}
	if strings.Count(usage.String(), "status  [") != 1 || !strings.Contains(usage.String(), "run     <model>") || !strings.Contains(usage.String(), "stop    [") {
		t.Fatalf("unexpected usage commands:\n%s", usage.String())
	}

	RenderAuthHint(&authBuf, false)
	if !strings.Contains(authBuf.String(), "colabllm login") {
		t.Fatalf("auth hint missing login command: %s", authBuf.String())
	}

	RenderLoginSetup(&loginBuf, `/tmp/oauth.json`, false)
	if !strings.Contains(loginBuf.String(), "SIGN IN SETUP") || !strings.Contains(loginBuf.String(), `/tmp/oauth.json`) || !strings.Contains(loginBuf.String(), "colaboratory.googleapis.com") {
		t.Fatalf("login setup missing expected text: %s", loginBuf.String())
	}

	RenderRunPlan(&runBuf, "qwen3-coder-70b-q4", "G4", "vLLM", 18100, []string{"POST /v1beta/runtimes (VARIANT_GPU, G4)", "DELETE /v1beta/runtimes/<id>"}, true, false)
	if !strings.Contains(runBuf.String(), "[DRY RUN]") || !strings.Contains(runBuf.String(), "http://127.0.0.1:18100") || !strings.Contains(runBuf.String(), "POST /v1beta/runtimes") {
		t.Fatalf("run plan missing expected text: %s", runBuf.String())
	}

	RenderDoctor(&doc, []CheckItem{
		{Name: "LOGIN", Status: "WARN", Detail: "not signed in yet", Fix: "run: colabllm login"},
		{Name: "QUOTA PROJ", Status: "OK", Detail: "my-proj"},
		{Name: "PORT 18100", Status: "OK", Detail: "127.0.0.1:18100 available"},
	}, false)
	if !strings.Contains(doc.String(), "FIX: run: colabllm login") || !strings.Contains(doc.String(), "my-proj") {
		t.Fatalf("doctor missing fix hint or quota project: %s", doc.String())
	}

	RenderSnippet(&snip, "glm-5.3-flash-2.51bpw", "CLAUDE CODE", []string{"export ANTHROPIC_BASE_URL=http://127.0.0.1:18100"}, false)
	if strings.Contains(snip.String(), "│") {
		t.Fatalf("snippet should not have │ walls: %s", snip.String())
	}
	if !strings.Contains(snip.String(), "export ANTHROPIC_BASE_URL=http://127.0.0.1:18100") {
		t.Fatalf("snippet missing URL: %s", snip.String())
	}

	var pickBuf bytes.Buffer
	RenderPicker(&pickBuf, "SIMULATED", 200, []string{"T4", "G4"}, []PickerItem{
		{ID: "Qwen/Qwen3-32B-Instruct-GGUF", GPU: "G4", Size: "18.6 GB", Format: "GGUF", Fit: "GPU", Hours: "19.9 hrs", EstTPS: 66},
	}, "", false)
	for _, want := range []string{"[PREVIEW]", "PICK A MODEL", "01", "Qwen/Qwen3-32B-Instruct-GGUF", "~ 66 tok/s", "19.9 hrs"} {
		if !strings.Contains(pickBuf.String(), want) {
			t.Fatalf("picker missing %q:\n%s", want, pickBuf.String())
		}
	}
}
