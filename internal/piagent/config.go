// Package piagent configures pi (~/.pi/agent/models.json), CA trust, and direct pi launch.
package piagent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
)

// BaseModelID strips an optional :quant suffix so pi's model ID matches llama-server --alias.
func BaseModelID(model string) string {
	id, _, _ := strings.Cut(strings.TrimSpace(model), ":")
	return id
}

// DefaultModelsPath resolves pi's models.json path honoring PI_CODING_AGENT_DIR.
func DefaultModelsPath() string {
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return filepath.Join(dir, "models.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".pi", "agent", "models.json")
}

// Configure merges a "colabgpu" OpenAI-compatible provider into ~/.pi/agent/models.json (0600).
func Configure(modelsPath string, info colab.ProxyInfo) (string, error) {
	if strings.TrimSpace(modelsPath) == "" {
		modelsPath = DefaultModelsPath()
	}
	root := make(map[string]any)
	if raw, err := os.ReadFile(modelsPath); err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
	} else if len(strings.TrimSpace(string(raw))) > 0 {
		if jerr := json.Unmarshal(raw, &root); jerr != nil {
			return "", fmt.Errorf("parse existing %s: %w (refusing to overwrite)", modelsPath, jerr)
		}
	}
	providers, _ := root["providers"].(map[string]any)
	if providers == nil {
		providers = make(map[string]any)
	}
	providers["colabgpu"] = colabgpuProviderConfig(info)
	root["providers"] = providers
	if err := os.MkdirAll(filepath.Dir(modelsPath), 0700); err != nil {
		return "", err
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return "", err
	}
	return modelsPath, os.WriteFile(modelsPath, append(out, '\n'), 0600)
}

func colabgpuProviderConfig(info colab.ProxyInfo) map[string]any {
	modelID := BaseModelID(info.Model)
	input := []string{"text"}
	if info.Vision {
		input = []string{"text", "image"}
	}
	entry := map[string]any{
		"id":        modelID,
		"name":      modelID + " (" + catalog.ChipDisplayName(info.GPU) + ")",
		"reasoning": true,
		"input":     input,
		"cost":      map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0},
	}
	if info.ContextSize > 0 {
		entry["contextWindow"] = info.ContextSize
		entry["maxTokens"] = min(16384, max(1024, info.ContextSize/4))
	}
	return map[string]any{
		"baseUrl": info.BaseURL,
		"api":     "openai-completions",
		"apiKey":  info.APIKey,
		"compat": map[string]any{
			"supportsStore":           false,
			"supportsDeveloperRole":   false,
			"supportsReasoningEffort": false,
			"maxTokensField":          "max_tokens",
			"thinkingFormat":          "qwen-chat-template",
		},
		"models": []any{entry},
	}
}

// CAEnvCommand prints the shell command trusting colabgpu's local ECDSA P-384 CA in Node/Bun.
func CAEnvCommand(caPath string) string {
	if runtime.GOOS == "windows" {
		return "$env:NODE_EXTRA_CA_CERTS='" + caPath + "'"
	}
	return "export NODE_EXTRA_CA_CERTS='" + caPath + "'"
}
