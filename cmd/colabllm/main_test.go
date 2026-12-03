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

func TestStatusClampAndUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"status", "--gpu", "RTX4090", "--cu", "-5", "--plain"}, &out, &errOut); err != nil {
		t.Fatalf("status preview failed: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "0.0 CU") || !strings.Contains(got, "valid: T4, L4, A100, H100, G4") {
		t.Fatalf("expected 0.0 CU clamp and GPU hint, got:\n%s", got)
	}

	var badOut, badErr bytes.Buffer
	err := run(context.Background(), []string{"run", "foo"}, &badOut, &badErr)
	if err == nil || !strings.Contains(err.Error(), `unknown command "run"`) {
		t.Fatalf("expected unknown command error, got %v", err)
	}
	if badOut.Len() != 0 || badErr.Len() != 0 {
		t.Fatalf("unknown command should not dump usage wall, got out=%q err=%q", badOut.String(), badErr.String())
	}
}
