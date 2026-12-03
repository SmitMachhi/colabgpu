package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestSnippetFlagsAndShell(t *testing.T) {
	var shOut, shErr bytes.Buffer
	if err := run(context.Background(), []string{"snippet", "glm-5.3-flash-2.51bpw", "--tool", "claude", "--shell", "sh", "--plain"}, &shOut, &shErr); err != nil {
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
	if err := run(context.Background(), []string{"snippet", "glm-5.3-flash-2.51bpw", "--tool", "claude", "--shell", "pwsh", "--plain"}, &pwOut, &pwErr); err != nil {
		t.Fatalf("run snippet pwsh failed: %v", err)
	}
	if !strings.Contains(pwOut.String(), `$env:ANTHROPIC_BASE_URL="http://127.0.0.1:18100"`) {
		t.Fatalf("expected pwsh snippet, got:\n%s", pwOut.String())
	}
}

func TestRunDryRunAndUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"status", "--gpu", "RTX4090", "--cu", "-5", "--plain"}, &out, &errOut); err != nil {
		t.Fatalf("status preview failed: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "0.0 CU") || !strings.Contains(got, "valid: T4, L4, A100, H100, G4") {
		t.Fatalf("expected 0.0 CU clamp and GPU hint, got:\n%s", got)
	}

	var vllmOut, vllmErr bytes.Buffer
	if err := run(context.Background(), []string{"run", "qwen3-coder-70b-q4", "--dry-run", "--plain"}, &vllmOut, &vllmErr); err != nil {
		t.Fatalf("dry-run qwen3-coder-70b-q4 failed: %v", err)
	}
	for _, want := range []string{"[DRY RUN]", "colab new -s colabllm --gpu G4", "vllm serve Qwen/Qwen3-Coder-70B-Instruct", "127.0.0.1:18100:127.0.0.1:8000", "colab stop -s colabllm"} {
		if !strings.Contains(vllmOut.String(), want) {
			t.Fatalf("vLLM dry-run missing %q:\n%s", want, vllmOut.String())
		}
	}

	var t4Out, t4Err bytes.Buffer
	if err := run(context.Background(), []string{"run", "qwen2.5-coder-14b-q4", "--dry-run", "--plain"}, &t4Out, &t4Err); err != nil {
		t.Fatalf("dry-run qwen2.5-coder-14b-q4 failed: %v", err)
	}
	if !strings.Contains(t4Out.String(), "GPU: T4") || !strings.Contains(t4Out.String(), "llama-server") {
		t.Fatalf("T4 dry-run missing GPU/runner:\n%s", t4Out.String())
	}

	var badOut, badErr bytes.Buffer
	err := run(context.Background(), []string{"bogus"}, &badOut, &badErr)
	if err == nil || !strings.Contains(err.Error(), `unknown command "bogus"`) {
		t.Fatalf("expected unknown command error, got %v", err)
	}
	if badOut.Len() != 0 || badErr.Len() != 0 {
		t.Fatalf("unknown command should not dump usage wall, got out=%q err=%q", badOut.String(), badErr.String())
	}
}
