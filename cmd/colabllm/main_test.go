package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestSnippetFlagsAfterPositionalArg(t *testing.T) {
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"snippet", "glm-5.3-flash-2.51bpw", "--tool", "claude", "--plain"}, &out, &errOut)
	if err != nil {
		t.Fatalf("run snippet failed: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "CLAUDE CODE") {
		t.Fatalf("expected CLAUDE CODE header, got:\n%s", got)
	}
	if strings.Contains(got, "ALL HARNESSES") || strings.Contains(got, "CODEX") {
		t.Fatalf("tool flag after model was ignored, got:\n%s", got)
	}
}
