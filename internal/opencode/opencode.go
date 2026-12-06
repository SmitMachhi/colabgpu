// Package opencode writes OpenCode provider config for the local PQC HTTPS endpoint.
package opencode

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/colab"
)

// DefaultConfigPath resolves OpenCode's user config file across Windows/macOS/Linux.
func defaultConfigPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "opencode", "opencode.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "opencode", "opencode.json")
}

// Configure merges a "colabllm" OpenAI-compatible provider into opencode.json (0600).
func Configure(configPath string, info colab.ProxyInfo) (string, error) {
	if configPath == "" {
		configPath = defaultConfigPath()
	}
	root := make(map[string]any)
	if raw, err := os.ReadFile(configPath); err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
	} else if len(strings.TrimSpace(string(raw))) > 0 {
		if jerr := json.Unmarshal(raw, &root); jerr != nil {
			return "", fmt.Errorf("parse existing %s: %w (refusing to overwrite)", configPath, jerr)
		}
	}
	if _, ok := root["$schema"]; !ok {
		root["$schema"] = "https://opencode.ai/config.json"
	}
	providers, _ := root["provider"].(map[string]any)
	if providers == nil {
		providers = make(map[string]any)
	}
	providers["colabllm"] = map[string]any{
		"npm":  "@ai-sdk/openai-compatible",
		"name": "colabllm (Colab PQC)",
		"options": map[string]any{
			"baseURL": info.BaseURL,
			"apiKey":  info.APIKey,
		},
		"models": map[string]any{
			info.Model: map[string]any{"name": info.Model + " (" + info.GPU + ")"},
		},
	}
	root["provider"] = providers
	if err := os.MkdirAll(filepath.Dir(configPath), 0700); err != nil {
		return "", err
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return "", err
	}
	return configPath, os.WriteFile(configPath, append(out, '\n'), 0600)
}

// CAEnvCommand prints the shell command trusting colabllm's local ECDSA P-384 CA in Node/OpenCode.
func CAEnvCommand(caPath string) string {
	if runtime.GOOS == "windows" {
		return "$env:NODE_EXTRA_CA_CERTS='" + caPath + "'"
	}
	return "export NODE_EXTRA_CA_CERTS='" + caPath + "'"
}
