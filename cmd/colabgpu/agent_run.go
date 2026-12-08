// agent_run.go builds child-process argv and env for Pi, Claude Code, and Codex (no global Claude/Codex edits).
package main

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
)

type AgentKind string

const (
	AgentPi     AgentKind = "pi"
	AgentClaude AgentKind = "claude"
	AgentCodex  AgentKind = "codex"
)

type AgentRun struct {
	Bin  string
	Argv []string
	Env  []string
	Note string
}

func buildAgentRun(kind AgentKind, info colab.ProxyInfo) (AgentRun, error) {
	if strings.TrimSpace(info.APIKey) == "" {
		return AgentRun{}, fmt.Errorf("missing proxy API key")
	}
	modelID := piagent.BaseModelID(info.Model)
	baseEnv := scrubAgentEnv(os.Environ())
	ca := strings.TrimSpace(info.CACertPath)
	switch kind {
	case AgentPi:
		if strings.TrimSpace(info.BaseURL) == "" {
			return AgentRun{}, fmt.Errorf("missing proxy base URL")
		}
		return AgentRun{
			Bin:  "pi",
			Argv: []string{"--no-extensions", "--no-skills", "--no-prompt-templates", "--thinking", "off", "--provider", "colabgpu", "--model", modelID},
			Env:  envSet(baseEnv, "NODE_EXTRA_CA_CERTS", ca),
		}, nil
	case AgentClaude:
		if strings.TrimSpace(info.LocalURL) == "" {
			return AgentRun{}, fmt.Errorf("missing proxy URL")
		}
		env := envSet(baseEnv, "ANTHROPIC_BASE_URL", info.LocalURL)
		env = envSet(env, "ANTHROPIC_AUTH_TOKEN", info.APIKey)
		env = envSet(env, "ANTHROPIC_MODEL", modelID)
		env = envSet(env, "ANTHROPIC_SMALL_FAST_MODEL", modelID)
		env = envSet(env, "NODE_EXTRA_CA_CERTS", ca)
		return AgentRun{Bin: "claude", Argv: []string{"--model", modelID}, Env: env}, nil
	case AgentCodex:
		if _, uerr := url.ParseRequestURI(info.BaseURL); uerr != nil || strings.ContainsAny(info.BaseURL, "\r\n\x00\"") {
			return AgentRun{}, fmt.Errorf("invalid proxy base URL")
		}
		prov := fmt.Sprintf(`model_providers.colabgpu={name="colabgpu",base_url=%q,env_key="OPENAI_API_KEY",wire_api="responses"}`, info.BaseURL)
		env := envSet(baseEnv, "OPENAI_API_KEY", info.APIKey)
		env = envSet(env, "CODEX_CA_CERTIFICATE", ca)
		env = envSet(env, "NODE_EXTRA_CA_CERTS", ca)
		return AgentRun{Bin: "codex", Argv: []string{"-c", prov, "-c", `model_provider="colabgpu"`, "-m", modelID}, Env: env}, nil
	default:
		return AgentRun{}, fmt.Errorf("unknown agent %q", kind)
	}
}

func launchAgentChild(kind AgentKind, info colab.ProxyInfo, in io.Reader, out, errOut io.Writer) error {
	run, err := buildAgentRun(kind, info)
	if err != nil {
		return err
	}
	bin, err := exec.LookPath(run.Bin)
	if err != nil {
		return fmt.Errorf("%s not found in PATH: %w", run.Bin, err)
	}
	lowBin := strings.ToLower(bin)
	if strings.HasSuffix(lowBin, ".cmd") || strings.HasSuffix(lowBin, ".bat") {
		for _, arg := range run.Argv {
			if strings.ContainsAny(arg, "&|<>^%\r\n") {
				return fmt.Errorf("unsafe metacharacter in %s argument", run.Bin)
			}
		}
	}
	if kind == AgentPi {
		if _, err := piagent.Configure("", info); err != nil {
			return err
		}
	}
	cmd := exec.Command(bin, run.Argv...)
	cmd.Env = run.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
	return cmd.Run()
}

func formatAgentEnv(info colab.ProxyInfo) string {
	id := piagent.BaseModelID(info.Model)
	return strings.Join([]string{
		"Claude: ANTHROPIC_BASE_URL=" + info.LocalURL + " ANTHROPIC_AUTH_TOKEN=" + info.APIKey + " ANTHROPIC_MODEL=" + id,
		"Codex:  OPENAI_BASE_URL=" + info.BaseURL + " OPENAI_API_KEY=" + info.APIKey + " -m " + id,
		"Trust:  NODE_EXTRA_CA_CERTS=" + info.CACertPath + " CODEX_CA_CERTIFICATE=" + info.CACertPath,
	}, "\n  ")
}

func scrubAgentEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		u := strings.ToUpper(strings.TrimSpace(k))
		if u == "COLABGPU_ACCESS_TOKEN" || u == "GOOGLE_OAUTH_ACCESS_TOKEN" || u == "CLAUDE_API_KEY" || u == "ANTHROPIC_API_KEY" {
			continue
		}
		out = append(out, e)
	}
	return out
}

func envSet(env []string, key, val string) []string {
	if strings.TrimSpace(val) == "" {
		return env
	}
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if len(e) >= len(prefix) && strings.EqualFold(e[:len(prefix)], prefix) {
			continue
		}
		out = append(out, e)
	}
	return append(out, prefix+val)
}
