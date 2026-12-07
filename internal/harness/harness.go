// Package harness configures OpenCode, Codex, Cursor, and Claude Code for colabgpu's PQC endpoint.
package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/opencode"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
)

type Result struct {
	Tool    string `json:"tool"`
	Path    string `json:"path"`
	EnvHint string `json:"env_hint,omitempty"`
}

// Configure writes provider configs for requested tools ("opencode", "codex", "cursor", "claude", "all", "detected").
func Configure(spec string, info colab.ProxyInfo) ([]Result, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locate home dir: %w", err)
	}
	targets := expandTargets(spec, home)
	var out []Result
	for _, t := range targets {
		var r Result
		switch t {
		case "pi":
			p, e := piagent.Configure("", info)
			err, r = e, Result{Tool: "pi", Path: p, EnvHint: piagent.CAEnvCommand(info.CACertPath)}
		case "opencode":
			p, e := opencode.Configure("", info)
			err, r = e, Result{Tool: "opencode", Path: p, EnvHint: opencode.CAEnvCommand(info.CACertPath)}
		case "codex":
			r, err = configureCodex(home, info)
		case "cursor":
			r, err = configureCursor(home, info)
		case "claude":
			r, err = configureClaude(home, info)
		default:
			return out, fmt.Errorf("unknown harness target %q (use pi, opencode, codex, cursor, claude, detected, or all)", t)
		}
		if err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}

func expandTargets(spec, home string) []string {
	s := strings.ToLower(strings.TrimSpace(spec))
	if s == "" || s == "detected" {
		var list []string
		if st, err := os.Stat(filepath.Join(home, ".pi")); (err == nil && st.IsDir()) || piagent.HasPi() {
			list = append(list, "pi")
		}
		list = append(list, "opencode")
		for _, pair := range [][2]string{{".codex", "codex"}, {".cursor", "cursor"}, {".claude", "claude"}} {
			if st, err := os.Stat(filepath.Join(home, pair[0])); err == nil && st.IsDir() {
				list = append(list, pair[1])
			}
		}
		return list
	}
	if s == "all" {
		return []string{"pi", "opencode", "codex", "cursor", "claude"}
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(s, ",") {
		k := strings.TrimSpace(part)
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func configureCodex(home string, info colab.ProxyInfo) (Result, error) {
	path := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return Result{}, err
	}
	existing := ""
	if raw, err := os.ReadFile(path); err == nil {
		existing = string(raw)
	} else if !os.IsNotExist(err) {
		return Result{}, err
	}
	const begin, end = "# BEGIN colabgpu", "# END colabgpu"
	block := fmt.Sprintf("%s\n[model_providers.colabgpu]\nname = \"colabgpu\"\nbase_url = %q\nenv_key = \"COLABGPU_API_KEY\"\nwire_api = \"chat\"\n%s\n", begin, info.BaseURL, end)
	next := replaceManagedBlock(existing, begin, end, block)
	if err := os.WriteFile(path, []byte(next), 0600); err != nil {
		return Result{}, err
	}
	hint := fmt.Sprintf("export COLABGPU_API_KEY='%s' SSL_CERT_FILE='%s'", info.APIKey, info.CACertPath)
	if runtime.GOOS == "windows" {
		hint = fmt.Sprintf("$env:COLABGPU_API_KEY='%s'; $env:SSL_CERT_FILE='%s'", info.APIKey, info.CACertPath)
	}
	return Result{Tool: "codex", Path: path, EnvHint: hint}, nil
}

func replaceManagedBlock(src, begin, end, block string) string {
	if i := strings.Index(src, begin); i >= 0 {
		if j := strings.Index(src[i:], end); j >= 0 {
			after := strings.TrimLeft(src[i+j+len(end):], "\r\n")
			before := strings.TrimRight(src[:i], "\r\n")
			if before != "" {
				before += "\n\n"
			}
			return before + block + after
		}
	}
	if strings.TrimSpace(src) == "" {
		return block
	}
	return strings.TrimRight(src, "\r\n") + "\n\n" + block
}

func configureCursor(home string, info colab.ProxyInfo) (Result, error) {
	path := filepath.Join(home, ".cursor", "colabgpu.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return Result{}, err
	}
	doc := map[string]any{
		"base_url": info.BaseURL, "api_key": info.APIKey, "model": info.Model, "ca_cert_path": info.CACertPath,
		"cursor_settings": map[string]string{"openaiBaseUrl": info.BaseURL, "overrideOpenAiKey": info.APIKey},
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return Result{}, err
	}
	return Result{Tool: "cursor", Path: path}, os.WriteFile(path, append(out, '\n'), 0600)
}

func configureClaude(home string, info colab.ProxyInfo) (Result, error) {
	path := filepath.Join(home, ".claude", "colabgpu.env")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return Result{}, err
	}
	anthropicBase := strings.TrimRight(info.LocalURL, "/")
	if anthropicBase == "" {
		anthropicBase = strings.TrimSuffix(strings.TrimRight(info.BaseURL, "/"), "/v1")
	}
	body := fmt.Sprintf("ANTHROPIC_BASE_URL=%s\nANTHROPIC_API_KEY=%s\nANTHROPIC_AUTH_TOKEN=%s\nANTHROPIC_MODEL=%s\nNODE_EXTRA_CA_CERTS=%s\nSSL_CERT_FILE=%s\nCOLABGPU_BASE_URL=%s\nCOLABGPU_API_KEY=%s\n",
		anthropicBase, info.APIKey, info.APIKey, info.Model, info.CACertPath, info.CACertPath, info.BaseURL, info.APIKey)
	return Result{Tool: "claude", Path: path}, os.WriteFile(path, []byte(body), 0600)
}
