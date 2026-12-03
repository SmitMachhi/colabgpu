package tools

import (
	"context"
	"strings"
	"testing"
)

func TestSnippetModes(t *testing.T) {
	for _, tc := range []struct {
		tool, shell, wantTitle, wantSub string
	}{
		{"claude", "sh", "CLAUDE CODE", "export ANTHROPIC_BASE_URL=http://127.0.0.1:18100"},
		{"claude", "pwsh", "CLAUDE CODE", `$env:ANTHROPIC_BASE_URL="http://127.0.0.1:18100"`},
		{"codex", "sh", "CODEX", "codex --model glm-5.3-flash-2.51bpw"},
		{"opencode", "pwsh", "OPENCODE", `$env:OPENAI_API_KEY="colabllm"`},
		{"all", "sh", "ALL TOOLS", "# OpenCode"},
	} {
		title, lines, err := Snippet("glm-5.3-flash-2.51bpw", tc.tool, tc.shell, 18100)
		if err != nil {
			t.Fatalf("Snippet(%q, %q) err: %v", tc.tool, tc.shell, err)
		}
		if title != tc.wantTitle {
			t.Fatalf("title = %q, want %q", title, tc.wantTitle)
		}
		if !strings.Contains(strings.Join(lines, "\n"), tc.wantSub) {
			t.Fatalf("lines for %q/%q missing %q: %v", tc.tool, tc.shell, tc.wantSub, lines)
		}
	}
	if _, _, err := Snippet("m", "bogus", "sh", 18100); err == nil {
		t.Fatal("expected error for unknown tool")
	}
	if _, _, err := Snippet("m", "claude", "fish", 18100); err == nil {
		t.Fatal("expected error for unknown shell")
	}
}

func TestRunDoctor(t *testing.T) {
	checks := RunDoctor(context.Background(), 0)
	if len(checks) != 4 {
		t.Fatalf("len(checks) = %d, want 4", len(checks))
	}
	wantNames := []string{"COLAB CLI", "ACCOUNT", "SSH", "PORT 18100"}
	for i, want := range wantNames {
		if checks[i].Name != want {
			t.Fatalf("checks[%d].Name = %q, want %q", i, checks[i].Name, want)
		}
	}
	if acct := checkAccount(context.Background(), nil); acct.Status != "INFO" {
		t.Fatalf("checkAccount(nil) = %+v, want INFO", acct)
	}
}
