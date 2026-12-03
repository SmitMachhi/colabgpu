package tools

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/auth"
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

func TestRunDoctorAndShortNetErr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := auth.Config{AccessTokenEnv: "dummy-tok", QuotaProject: "proj-1", HTTPClient: srv.Client()}
	checks := RunDoctor(context.Background(), cfg, 0)
	if len(checks) != 4 {
		t.Fatalf("len(checks) = %d, want 4", len(checks))
	}
	wantNames := []string{"LOGIN", "QUOTA PROJ", "COLAB API", "PORT 18100"}
	for i, want := range wantNames {
		if checks[i].Name != want {
			t.Fatalf("checks[%d].Name = %q, want %q", i, checks[i].Name, want)
		}
	}
	if checks[0].Status != "OK" || checks[1].Status != "OK" || checks[1].Detail != "proj-1" {
		t.Fatalf("unexpected login/quota checks: %+v", checks[:2])
	}
	if got := shortNetErr(errors.New("tls: failed to verify certificate: x509: unknown authority")); !strings.Contains(got, "TLS check failed") {
		t.Fatalf("shortNetErr(x509) = %q", got)
	}
}
