package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/colab"
)

func TestConfigurePreservesExistingProviders(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "opencode", "opencode.json")
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0700)
	_ = os.WriteFile(cfgPath, []byte(`{"provider":{"other":{"name":"Existing"}}}`), 0600)

	info := colab.ProxyInfo{
		Model:   "unsloth/Qwen3.8-27B-GGUF",
		GPU:     "A100",
		BaseURL: "https://127.0.0.1:18100/v1",
		APIKey:  "sk-colabllm-test",
	}
	outPath, err := Configure(cfgPath, info)
	if err != nil || outPath != cfgPath {
		t.Fatalf("Configure = (%q, %v)", outPath, err)
	}
	raw, _ := os.ReadFile(cfgPath)
	s := string(raw)
	for _, want := range []string{"https://opencode.ai/config.json", `"other"`, `"colabllm"`, `"https://127.0.0.1:18100/v1"`, `"sk-colabllm-test"`, `"unsloth/Qwen3.8-27B-GGUF"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in %s", want, s)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
}
