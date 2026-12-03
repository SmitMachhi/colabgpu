package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestSnippetFlagsAndShell(t *testing.T) {
	var shOut, shErr bytes.Buffer
	if err := run(context.Background(), []string{"snippet", "glm-5.3-flash-2.51bpw", "--tool", "claude", "--shell", "sh", "--plain"}, strings.NewReader(""), &shOut, &shErr); err != nil {
		t.Fatalf("run snippet sh failed: %v", err)
	}
	got := shOut.String()
	if !strings.Contains(got, "CLAUDE CODE") || !strings.Contains(got, "export ANTHROPIC_BASE_URL=") {
		t.Fatalf("expected CLAUDE CODE sh snippet, got:\n%s", got)
	}
	if strings.Contains(got, "ALL TOOLS") || strings.Contains(got, "CODEX") {
		t.Fatalf("tool flag after model was ignored, got:\n%s", got)
	}

	var pwOut, pwErr bytes.Buffer
	if err := run(context.Background(), []string{"snippet", "glm-5.3-flash-2.51bpw", "--tool", "claude", "--shell", "pwsh", "--plain"}, strings.NewReader(""), &pwOut, &pwErr); err != nil {
		t.Fatalf("run snippet pwsh failed: %v", err)
	}
	if !strings.Contains(pwOut.String(), `$env:ANTHROPIC_BASE_URL="http://127.0.0.1:18100"`) {
		t.Fatalf("expected pwsh snippet, got:\n%s", pwOut.String())
	}
}

func TestRunDryRunAndUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"status", "--gpu", "RTX4090", "--cu", "-5", "--plain"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("status preview failed: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "0.0 CU") || !strings.Contains(got, "valid: T4, L4, A100, H100, G4") {
		t.Fatalf("expected 0.0 CU clamp and GPU hint, got:\n%s", got)
	}

	var vllmOut, vllmErr bytes.Buffer
	if err := run(context.Background(), []string{"run", "qwen3-coder-70b-q4", "--dry-run", "--plain"}, strings.NewReader(""), &vllmOut, &vllmErr); err != nil {
		t.Fatalf("dry-run qwen3-coder-70b-q4 failed: %v", err)
	}
	for _, want := range []string{"[DRY RUN]", "POST /v1beta/runtimes (VARIANT_GPU, G4)", "vllm serve Qwen/Qwen3-Coder-70B-Instruct", "http://127.0.0.1:18100", "DELETE /v1beta/runtimes/<id>"} {
		if !strings.Contains(vllmOut.String(), want) {
			t.Fatalf("vLLM dry-run missing %q:\n%s", want, vllmOut.String())
		}
	}

	var t4Out, t4Err bytes.Buffer
	if err := run(context.Background(), []string{"run", "qwen2.5-coder-14b-q4", "--dry-run", "--plain"}, strings.NewReader(""), &t4Out, &t4Err); err != nil {
		t.Fatalf("dry-run qwen2.5-coder-14b-q4 failed: %v", err)
	}
	if !strings.Contains(t4Out.String(), "GPU: T4") || !strings.Contains(t4Out.String(), "llama-server") {
		t.Fatalf("T4 dry-run missing GPU/runner:\n%s", t4Out.String())
	}

	var badOut, badErr bytes.Buffer
	err := run(context.Background(), []string{"bogus"}, strings.NewReader(""), &badOut, &badErr)
	if err == nil || !strings.Contains(err.Error(), `unknown command "bogus"`) {
		t.Fatalf("expected unknown command error, got %v", err)
	}
	if badOut.Len() != 0 || badErr.Len() != 0 {
		t.Fatalf("unknown command should not dump usage wall, got out=%q err=%q", badOut.String(), badErr.String())
	}
}

func TestPickInteractiveAndQuit(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"pick", "--gpu", "T4,L4,A100,G4", "--cu", "200", "--plain"}, strings.NewReader("1\n"), &out, &errOut); err != nil {
		t.Fatalf("pick failed: %v", err)
	}
	got := out.String()
	for _, want := range []string{"PICK A MODEL", "01", "tok/s", "Pick [1-", "[DRY RUN]", "POST /v1beta/runtimes"} {
		if !strings.Contains(got, want) {
			t.Fatalf("pick output missing %q:\n%s", want, got)
		}
	}

	var qOut, qErr bytes.Buffer
	if err := run(context.Background(), []string{"pick", "--gpu", "T4", "--cu", "100", "--plain"}, strings.NewReader("q\n"), &qOut, &qErr); err != nil {
		t.Fatalf("pick quit failed: %v", err)
	}
	if strings.Contains(qOut.String(), "[DRY RUN]") {
		t.Fatalf("expected quit to skip launch plan:\n%s", qOut.String())
	}

	var clOut, clErr bytes.Buffer
	if err := run(context.Background(), []string{"--claude", "--gpu", "T4", "--cu", "100", "--plain"}, strings.NewReader("1\n"), &clOut, &clErr); err != nil {
		t.Fatalf("flag-first --claude pick failed: %v", err)
	}
	if !strings.Contains(clOut.String(), "CLAUDE CODE") || !strings.Contains(clOut.String(), "ANTHROPIC_MODEL") {
		t.Fatalf("expected tool snippet on --claude dry-run, got:\n%s", clOut.String())
	}

	var badToolOut, badToolErr bytes.Buffer
	if err := run(context.Background(), []string{"run", "qwen3-coder-70b-q4", "--claude", "--codex", "--dry-run"}, strings.NewReader(""), &badToolOut, &badToolErr); err == nil {
		t.Fatal("expected error for conflicting --claude --codex flags")
	}
}
