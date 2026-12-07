// launch.go probes live llama.cpp n_ctx, persists NODE_EXTRA_CA_CERTS, and launches pi directly.
package piagent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
)

// ProbeContextSize queries /props then /slots on the local PQC gateway for llama.cpp's active n_ctx.
func ProbeContextSize(ctx context.Context, client *http.Client, localURL, apiKey string) int {
	if client == nil || strings.TrimSpace(localURL) == "" {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	base := strings.TrimRight(localURL, "/")
	var props struct {
		DefaultGenerationSettings struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if fetchLocalJSON(ctx, client, base+"/props", apiKey, &props) && props.DefaultGenerationSettings.NCtx > 0 {
		return props.DefaultGenerationSettings.NCtx
	}
	return probeSlotContext(ctx, client, base, apiKey)
}

func probeSlotContext(ctx context.Context, client *http.Client, baseURL, apiKey string) int {
	var slots []struct {
		NCtx int `json:"n_ctx"`
	}
	if fetchLocalJSON(ctx, client, baseURL+"/slots", apiKey, &slots) && len(slots) > 0 && slots[0].NCtx > 0 {
		return slots[0].NCtx
	}
	return 0
}

func fetchLocalJSON(ctx context.Context, client *http.Client, url, apiKey string, dst any) bool {
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300 && json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst) == nil
}

// PersistCATrust stores NODE_EXTRA_CA_CERTS for future shells without overwriting an unrelated path.
func PersistCATrust(caPath string) (bool, string) {
	caPath = strings.TrimSpace(caPath)
	if caPath == "" {
		return false, ""
	}
	if cur := strings.TrimSpace(os.Getenv("NODE_EXTRA_CA_CERTS")); cur != "" && !samePath(cur, caPath) {
		return false, "kept existing NODE_EXTRA_CA_CERTS"
	}
	if runtime.GOOS == "windows" {
		return persistWindowsCA(caPath)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false, ""
	}
	rcName := ".bashrc"
	if runtime.GOOS == "darwin" || strings.Contains(os.Getenv("SHELL"), "zsh") {
		rcName = ".zshrc"
	}
	return PersistShellProfile(filepath.Join(home, rcName), caPath)
}

func persistWindowsCA(caPath string) (bool, string) {
	if out, err := exec.Command("reg.exe", "query", `HKCU\Environment`, "/v", "NODE_EXTRA_CA_CERTS").Output(); err == nil {
		if !samePath(parseRegValue(string(out)), caPath) {
			return false, "kept existing NODE_EXTRA_CA_CERTS"
		}
	}
	if exec.Command("setx", "NODE_EXTRA_CA_CERTS", caPath).Run() != nil {
		return false, ""
	}
	return true, "CA saved for future terminals"
}

func parseRegValue(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if i := strings.Index(line, "REG_"); i >= 0 {
			fields := strings.Fields(line[i:])
			if len(fields) >= 2 {
				return strings.TrimSpace(strings.Join(fields[1:], " "))
			}
		}
	}
	return ""
}

func samePath(a, b string) bool {
	ca, cb := filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// PersistShellProfile appends NODE_EXTRA_CA_CERTS export to a shell startup file once.
func PersistShellProfile(rcPath, caPath string) (bool, string) {
	raw, err := os.ReadFile(rcPath)
	if err != nil && !os.IsNotExist(err) {
		return false, ""
	}
	if strings.Contains(string(raw), "NODE_EXTRA_CA_CERTS") {
		return false, "NODE_EXTRA_CA_CERTS already in " + filepath.Base(rcPath)
	}
	line := "export NODE_EXTRA_CA_CERTS='" + strings.ReplaceAll(caPath, "'", `'\''`) + "' # colabgpu\n"
	content := string(raw)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if os.WriteFile(rcPath, []byte(content+line), 0600) != nil {
		return false, ""
	}
	return true, "CA added to " + filepath.Base(rcPath)
}

// RunCommand formats the clean vanilla pi command wired to colabgpu's PQC provider.
func RunCommand(model string) string {
	return "pi --no-extensions --no-skills --no-prompt-templates --thinking off --provider colabgpu --model " + BaseModelID(model)
}

// BuildPiCmd constructs a vanilla pi launch command with NODE_EXTRA_CA_CERTS and colabgpu flags.
func BuildPiCmd(bin string, info colab.ProxyInfo) *exec.Cmd {
	cmd := exec.Command(bin, "--no-extensions", "--no-skills", "--no-prompt-templates", "--thinking", "off", "--provider", "colabgpu", "--model", BaseModelID(info.Model))
	if ca := strings.TrimSpace(info.CACertPath); ca != "" {
		cmd.Env = withEnv(os.Environ(), "NODE_EXTRA_CA_CERTS", ca)
	}
	return cmd
}

// LaunchPi opens the interactive pi agent wired directly to colabgpu's PQC endpoint.
func LaunchPi(info colab.ProxyInfo, in io.Reader, out, errOut io.Writer) error {
	bin, err := FindPi()
	if err != nil {
		return err
	}
	cmd := BuildPiCmd(bin, info)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
	return cmd.Run()
}

func withEnv(env []string, key, val string) []string {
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
