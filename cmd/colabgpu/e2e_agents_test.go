package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2EAgentLauncherSubmenuAndZeroGlobalMutation(t *testing.T) {
	work := t.TempDir()
	binDir := filepath.Join(work, "bin")
	_ = os.MkdirAll(binDir, 0755)
	fakeSrc := filepath.Join(work, "fake.go")
	src := `package main
import ("encoding/json"; "os")
func main() {
	env := map[string]string{}
	for _, k := range []string{"ANTHROPIC_BASE_URL","ANTHROPIC_AUTH_TOKEN","ANTHROPIC_MODEL","ANTHROPIC_API_KEY","OPENAI_API_KEY","NODE_EXTRA_CA_CERTS","SSL_CERT_FILE","CODEX_CA_CERTIFICATE","COLABGPU_ACCESS_TOKEN"} {
		if v, ok := os.LookupEnv(k); ok { env[k] = v }
	}
	b, _ := json.Marshal(map[string]any{"args": os.Args[1:], "env": env})
	_ = os.WriteFile(os.Getenv("AGENT_CAPTURE"), b, 0600)
}`
	_ = os.WriteFile(fakeSrc, []byte(src), 0644)
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	masterBin := filepath.Join(binDir, "pi"+ext)
	if out, err := exec.Command("go", "build", "-o", masterBin, fakeSrc).CombinedOutput(); err != nil {
		t.Fatalf("build fake agent helper: %v\n%s", err, out)
	}
	rawBin, _ := os.ReadFile(masterBin)
	for _, name := range []string{"claude", "codex"} {
		_ = os.WriteFile(filepath.Join(binDir, name+ext), rawBin, 0755)
	}

	home := filepath.Join(work, "home")
	claudeCfg := filepath.Join(home, ".claude", "settings.json")
	codexCfg := filepath.Join(home, ".codex", "config.toml")
	_ = os.MkdirAll(filepath.Dir(claudeCfg), 0700)
	_ = os.MkdirAll(filepath.Dir(codexCfg), 0700)
	_ = os.WriteFile(claudeCfg, []byte(`{"theme":"dark"}`), 0600)
	_ = os.WriteFile(codexCfg, []byte("model = \"gpt-5\"\n"), 0600)
	hashOf := func(p string) [32]byte {
		b, _ := os.ReadFile(p)
		return sha256.Sum256(b)
	}
	claudeBefore, codexBefore := hashOf(claudeCfg), hashOf(codexCfg)

	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	t.Setenv("CODEX_HOME", filepath.Dir(codexCfg))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Dir(claudeCfg))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("COLABGPU_ACCESS_TOKEN", "ya29.secret-oauth-should-never-leak")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-secret-should-never-leak")

	caPath := filepath.Join(work, "ca.pem")
	sysCAPath := filepath.Join(work, "sys.pem")
	_ = os.WriteFile(caPath, []byte("CERT"), 0600)
	_ = os.WriteFile(sysCAPath, []byte("SYS"), 0600)
	t.Setenv("SSL_CERT_FILE", sysCAPath)
	info := colab.ProxyInfo{
		Model: "org/Qwen4-35B:Q4_K_M", GPU: "G4",
		LocalURL: "https://127.0.0.1:18100", BaseURL: "https://127.0.0.1:18100/v1",
		APIKey: "sk-colabgpu-test", CACertPath: caPath, Vision: true, ContextSize: 65536,
	}

	// Render submenu: strictly 5 rows.
	var menuBuf bytes.Buffer
	tui.RenderAgentMenu(&menuBuf, info, 0, "")
	for _, want := range []string{"Pi (vanilla", "Claude Code", "Codex", "Show export env vars", "Back"} {
		if !strings.Contains(menuBuf.String(), want) {
			t.Fatalf("RenderAgentMenu missing %q:\n%s", want, menuBuf.String())
		}
	}

	type capOut struct {
		Args []string          `json:"args"`
		Env  map[string]string `json:"env"`
	}
	runOne := func(kind AgentKind) capOut {
		capPath := filepath.Join(work, string(kind)+".json")
		t.Setenv("AGENT_CAPTURE", capPath)
		var outBuf bytes.Buffer
		if err := launchAgentChild(kind, info, strings.NewReader(""), &outBuf, &outBuf); err != nil {
			t.Fatalf("launchAgentChild(%s): %v", kind, err)
		}
		var out capOut
		raw, _ := os.ReadFile(capPath)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s capture: %v", kind, err)
		}
		if _, leaked := out.Env["COLABGPU_ACCESS_TOKEN"]; leaked {
			t.Fatalf("%s child inherited COLABGPU_ACCESS_TOKEN!", kind)
		}
		if _, leaked := out.Env["ANTHROPIC_API_KEY"]; leaked {
			t.Fatalf("%s child inherited ANTHROPIC_API_KEY!", kind)
		}
		return out
	}

	piOut := runOne(AgentPi)
	if !strings.Contains(strings.Join(piOut.Args, " "), "--provider colabgpu --model org/Qwen4-35B") || piOut.Env["NODE_EXTRA_CA_CERTS"] != caPath {
		t.Fatalf("bad pi launch: %+v", piOut)
	}
	clOut := runOne(AgentClaude)
	if clOut.Env["SSL_CERT_FILE"] != sysCAPath || clOut.Env["ANTHROPIC_BASE_URL"] != info.LocalURL || clOut.Env["ANTHROPIC_AUTH_TOKEN"] != info.APIKey || clOut.Env["ANTHROPIC_MODEL"] != "org/Qwen4-35B" || clOut.Env["NODE_EXTRA_CA_CERTS"] != caPath {
		t.Fatalf("bad claude launch: %+v", clOut)
	}
	cxOut := runOne(AgentCodex)
	if cxOut.Env["SSL_CERT_FILE"] != sysCAPath || cxOut.Env["OPENAI_API_KEY"] != info.APIKey || cxOut.Env["CODEX_CA_CERTIFICATE"] != caPath || !strings.Contains(strings.Join(cxOut.Args, " "), `wire_api="responses"`) {
		t.Fatalf("bad codex launch: %+v", cxOut)
	}
	if hashOf(claudeCfg) != claudeBefore || hashOf(codexCfg) != codexBefore {
		t.Fatal("Claude or Codex global config file was mutated!")
	}
	if _, err := buildAgentRun(AgentClaude, colab.ProxyInfo{LocalURL: "https://127.0.0.1:18100"}); err == nil {
		t.Fatal("expected buildAgentRun to fail when APIKey is empty")
	}
	if _, err := buildAgentRun(AgentCodex, colab.ProxyInfo{APIKey: "sk-1", BaseURL: "https://127.0.0.1:18100/v1\ninject"}); err == nil {
		t.Fatal("expected buildAgentRun(Codex) to reject newline in BaseURL")
	}
}
