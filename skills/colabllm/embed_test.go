package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbedAndInstall(t *testing.T) {
	if !strings.Contains(Content, "name: colabllm") || !strings.Contains(Content, "colabllm status --json") || !strings.Contains(Content, "X25519MLKEM768") {
		t.Fatalf("unexpected embedded SKILL.md:\n%s", Content)
	}
	dir := t.TempDir()
	paths, err := Install(dir)
	if err != nil || len(paths) != 1 {
		t.Fatalf("Install(%q) = (%v, %v)", dir, paths, err)
	}
	want := filepath.Join(dir, "colabllm", "SKILL.md")
	if paths[0] != want {
		t.Fatalf("path = %q, want %q", paths[0], want)
	}
	raw, err := os.ReadFile(want)
	if err != nil || string(raw) != Content {
		t.Fatalf("written SKILL.md mismatch: err=%v", err)
	}
}
