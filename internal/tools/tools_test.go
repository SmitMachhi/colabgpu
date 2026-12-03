package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/auth"
)

func TestSnippetModes(t *testing.T) {
	for _, tc := range []struct {
		tool, wantTitle, wantSub string
	}{
		{"claude", "CLAUDE CODE", "export ANTHROPIC_BASE_URL=http://127.0.0.1:18100"},
		{"codex", "CODEX", "codex --model glm-5.3-flash-2.51bpw"},
		{"opencode", "OPENCODE", "opencode -m glm-5.3-flash-2.51bpw"},
		{"all", "ALL HARNESSES", "# OpenCode"},
	} {
		title, lines, err := Snippet("glm-5.3-flash-2.51bpw", tc.tool, 18100)
		if err != nil {
			t.Fatalf("Snippet(%q) err: %v", tc.tool, err)
		}
		if title != tc.wantTitle {
			t.Fatalf("title = %q, want %q", title, tc.wantTitle)
		}
		if !strings.Contains(strings.Join(lines, "\n"), tc.wantSub) {
			t.Fatalf("lines for %q missing %q: %v", tc.tool, tc.wantSub, lines)
		}
	}
	if _, _, err := Snippet("m", "bogus", 18100); err == nil {
		t.Fatal("expected error for unknown tool")
	}
}

func TestRunDoctor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := auth.Config{AccessTokenEnv: "dummy-tok", HTTPClient: srv.Client()}
	checks := RunDoctor(context.Background(), cfg, 0)
	if len(checks) != 5 {
		t.Fatalf("len(checks) = %d, want 5", len(checks))
	}
	if checks[0].Name != "AUTH" || checks[0].Status != "OK" {
		t.Fatalf("AUTH check = %+v, want OK", checks[0])
	}
}
