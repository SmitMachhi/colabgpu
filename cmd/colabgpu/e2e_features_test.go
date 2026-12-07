package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/harness"
	"github.com/SmitMachhi/colabgpu/internal/infer"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2ELazyWakeDaemonSleepAndHotSwap(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/v1/models") {
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"live"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"c1","choices":[{"message":{"role":"assistant","content":"hi"}}]}`)
	}))
	defer backend.Close()

	var wakes, sleeps atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	info, err := colab.StartLazyProxy(ctx, colab.LazyConfig{
		StateDir: t.TempDir(), Port: 0, DefaultModel: "unsloth/ModelA-GGUF",
		Idle: 120 * time.Millisecond, IdleTick: 25 * time.Millisecond,
		Wake: func(_ context.Context, model string) (colab.WakeTarget, error) {
			time.Sleep(40 * time.Millisecond)
			wakes.Add(1)
			return colab.WakeTarget{
				Info: colab.ProxyInfo{Model: model, RemoteModel: model, GPU: "T4", UseSubpathProxy: true},
				Conn: colab.ConnectionInfo{URL: backend.URL, Token: "tok"},
			}, nil
		},
		Sleep: func(colab.WakeTarget) { sleeps.Add(1) },
	}, cancel)
	if err != nil {
		t.Fatalf("StartLazyProxy: %v", err)
	}
	hc := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 5*time.Second)

	resp := doAuthReq(t, hc, http.MethodGet, info.BaseURL+"/models", info.APIKey, "")
	resp.Body.Close()
	if wakes.Load() != 0 {
		t.Fatalf("GET /v1/models should NOT wake GPU, got wakes=%d", wakes.Load())
	}

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := doAuthReq(t, hc, http.MethodPost, info.BaseURL+"/chat/completions", info.APIKey, `{"model":"unsloth/ModelA-GGUF"}`)
			r.Body.Close()
		}()
	}
	wg.Wait()
	if wakes.Load() != 1 {
		t.Fatalf("concurrent cold prompts should coalesce to 1 wake, got %d", wakes.Load())
	}

	r := doAuthReq(t, hc, http.MethodPost, info.BaseURL+"/chat/completions", info.APIKey, `{"model":"other/ModelB-GGUF"}`)
	r.Body.Close()
	if wakes.Load() != 2 {
		t.Fatalf("different org/repo should hot-swap wake=2, got %d", wakes.Load())
	}

	deadline := time.Now().Add(2 * time.Second)
	for sleeps.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if sleeps.Load() == 0 {
		t.Fatal("expected idle reaper to sleep GPU")
	}
	r = doAuthReq(t, hc, http.MethodPost, info.BaseURL+"/chat/completions", info.APIKey, `{"model":"other/ModelB-GGUF"}`)
	r.Body.Close()
	if wakes.Load() != 3 {
		t.Fatalf("expected re-wake=3 after idle sleep, got %d", wakes.Load())
	}
	r = doAuthReq(t, hc, http.MethodPost, info.LocalURL+"/_colabgpu/stop", info.APIKey, "")
	r.Body.Close()
}

func doAuthReq(t *testing.T, hc *http.Client, method, url, key, body string) *http.Response {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, url, rd)
	req.Header.Set("Authorization", "Bearer "+key)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s status=%d body=%s", method, url, resp.StatusCode, b)
	}
	return resp
}

func TestE2EBootParallelDownloaderAndDriveCache(t *testing.T) {
	_, bootCmd := colab.BuildBootCommand("unsloth/Qwen3.8-27B-GGUF", "", 0)
	const marker = "b64decode('"
	i := strings.Index(bootCmd, marker)
	if i < 0 {
		t.Fatalf("missing b64decode in %q", bootCmd)
	}
	rest := bootCmd[i+len(marker):]
	j := strings.Index(rest, "'")
	raw, err := base64.StdEncoding.DecodeString(rest[:j])
	if err != nil {
		t.Fatalf("decode embedded boot script: %v", err)
	}
	py := string(raw)
	if strings.Contains(py, "apt-get") {
		t.Fatal("boot_llama.py should use stdlib parallel fetch instead of apt-get")
	}
	for _, want := range []string{"ThreadPoolExecutor", "Range", "detect_cache_root", "/content/drive/MyDrive", "vram_bytes * 0.80", "stop_existing_server", "/tmp/colabgpu_llama.pid"} {
		if !strings.Contains(py, want) {
			t.Fatalf("embedded boot script missing %q", want)
		}
	}
}

func TestE2EChatMultiTurnSlashCommandsAndBench(t *testing.T) {
	var seen [][]infer.Message
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []infer.Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, body.Messages)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}],\"timings\":{\"predicted_n\":4,\"predicted_per_second\":42.5}}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	input := strings.Join([]string{"/system concise", "hello", "follow up", "/bench", "/stats", "/clear", "fresh turn", "/help", "/quit"}, "\n") + "\n"
	var out bytes.Buffer
	tpsCalls := 0
	err := tui.ChatLoop(context.Background(), srv.Client(), srv.URL, "sk-test", "org/model", strings.NewReader(input), &out, func(float64) { tpsCalls++ })
	if err != nil {
		t.Fatalf("ChatLoop: %v", err)
	}
	if len(seen) != 4 {
		t.Fatalf("expected 4 API turns (hello, follow up, bench, fresh), got %d", len(seen))
	}
	if len(seen[0]) != 2 || seen[0][0].Role != "system" || seen[0][1].Content != "hello" {
		t.Fatalf("turn 1 messages mismatch: %+v", seen[0])
	}
	if len(seen[1]) != 4 || seen[1][2].Content != "ok" || seen[1][3].Content != "follow up" {
		t.Fatalf("turn 2 multi-turn memory mismatch: %+v", seen[1])
	}
	if len(seen[2]) != 1 {
		t.Fatalf("/bench should send standalone prompt without history, got %+v", seen[2])
	}
	if len(seen[3]) != 2 || seen[3][1].Content != "fresh turn" {
		t.Fatalf("post-/clear turn should drop prior history but keep system prompt: %+v", seen[3])
	}
	if !strings.Contains(out.String(), "Benchmark ·") || !strings.Contains(out.String(), "Avg TTFT:") || tpsCalls < 4 {
		t.Fatalf("missing benchmark card or stats in chat output:\n%s", out.String())
	}
}

func TestE2EAgentHarnessConfigs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	codexTOML := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexTOML), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexTOML, []byte("model = \"o3\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	info := colab.ProxyInfo{Model: "unsloth/Qwen3.8-27B-GGUF", GPU: "G4", BaseURL: "https://127.0.0.1:18100/v1", APIKey: "sk-colabgpu-abc", CACertPath: "/tmp/ca.pem"}
	res, err := harness.Configure("all", info)
	if err != nil || len(res) != 5 {
		t.Fatalf("Configure(all) = (%+v, %v)", res, err)
	}
	if _, err := harness.Configure("all", info); err != nil {
		t.Fatalf("second Configure(all): %v", err)
	}
	rawCodex, _ := os.ReadFile(codexTOML)
	if strings.Count(string(rawCodex), "[model_providers.colabgpu]") != 1 || !strings.Contains(string(rawCodex), `model = "o3"`) {
		t.Fatalf("unexpected codex config.toml:\n%s", rawCodex)
	}
	for _, p := range []string{
		filepath.Join(home, ".pi", "agent", "models.json"),
		filepath.Join(home, ".cursor", "colabgpu.json"),
		filepath.Join(home, ".claude", "colabgpu.env"),
		filepath.Join(home, ".config", "opencode", "opencode.json"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("missing generated config %s: %v", p, err)
		}
	}
}

func TestE2ELogoutClearsTokenAndOAuth(t *testing.T) {
	cli := buildCLI(t)
	tokPath := filepath.Join(cli.stateDir(), "token.json")
	oauthPath := filepath.Join(cli.stateDir(), "oauth.json")
	caPath := filepath.Join(cli.stateDir(), "ca.pem")
	benchPath := filepath.Join(cli.stateDir(), "bench.json")
	adcPath := filepath.Join(cli.appDir, ".config", "gcloud", "application_default_credentials.json")
	if runtime.GOOS == "windows" {
		adcPath = filepath.Join(cli.appDir, "gcloud", "application_default_credentials.json")
	}
	for _, p := range []string{tokPath, oauthPath, caPath, benchPath, adcPath} {
		_ = os.MkdirAll(filepath.Dir(p), 0700)
	}
	_ = os.WriteFile(tokPath, []byte(`{"access_token":"x"}`), 0600)
	_ = os.WriteFile(adcPath, []byte(`{"type":"authorized_user","refresh_token":"r"}`), 0600)
	_ = os.WriteFile(oauthPath, []byte(`{"installed":{"client_id":"c"}}`), 0600)
	_ = os.WriteFile(caPath, []byte("PEM"), 0600)
	_ = os.WriteFile(benchPath, []byte("{}"), 0600)

	if out, code := cli.run("", "logout"); code != 0 || !strings.Contains(out, "Logged out") {
		t.Fatalf("logout = (%d, %q)", code, out)
	}
	for _, gone := range []string{tokPath, adcPath} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed on plain logout, err=%v", gone, err)
		}
	}
	for _, kept := range []string{oauthPath, caPath} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s preserved on plain logout, err=%v", kept, err)
		}
	}
	if out, code := cli.run("", "logout", "--reset"); code != 0 || !strings.Contains(out, "Logged out") {
		t.Fatalf("logout --reset = (%d, %q)", code, out)
	}
	for _, gone := range []string{oauthPath, caPath, benchPath} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed with --reset, err=%v", gone, err)
		}
	}
	if out, code := cli.run("", "logout"); code != 0 || !strings.Contains(out, "Already logged out") {
		t.Fatalf("idempotent logout = (%d, %q)", code, out)
	}

	svcDir := t.TempDir()
	svcPath := filepath.Join(svcDir, "svc.json")
	_ = os.WriteFile(svcPath, []byte(`{"type":"service_account","client_email":"a@b.iam.gserviceaccount.com"}`), 0600)
	t.Setenv("APPDATA", svcDir)
	t.Setenv("HOME", svcDir)
	t.Setenv("USERPROFILE", svcDir)
	t.Setenv("XDG_CONFIG_HOME", svcDir)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", svcPath)
	if _, err := auth.Logout(true); err != nil {
		t.Fatalf("auth.Logout(true): %v", err)
	}
	if _, err := os.Stat(svcPath); err != nil {
		t.Fatalf("service_account credentials must never be deleted by Logout: %v", err)
	}
}

func TestE2EAnthropicXAPIKeyAndMessagesProxy(t *testing.T) {
	var seenKey, seenAuth, seenPath string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenKey, seenAuth, seenPath = r.Header.Get("x-api-key"), r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"hi"}]}`)
	}))
	defer backend.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	info, err := colab.StartLazyProxy(ctx, colab.LazyConfig{
		StateDir: t.TempDir(), Port: 0, DefaultModel: "unsloth/ModelA-GGUF", Idle: time.Minute,
		Wake: func(_ context.Context, model string) (colab.WakeTarget, error) {
			return colab.WakeTarget{
				Info: colab.ProxyInfo{Model: model, RemoteModel: model, GPU: "T4", UseSubpathProxy: true},
				Conn: colab.ConnectionInfo{URL: backend.URL, Token: "tok"},
			}, nil
		},
	}, cancel)
	if err != nil {
		t.Fatalf("StartLazyProxy: %v", err)
	}
	hc := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 5*time.Second)

	reqBad, _ := http.NewRequest(http.MethodPost, info.LocalURL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet"}`))
	reqBad.Header.Set("x-api-key", "wrong-key")
	if resp, err := hc.Do(reqBad); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong x-api-key, got (%v, %v)", resp, err)
	} else {
		resp.Body.Close()
	}

	reqOK, _ := http.NewRequest(http.MethodPost, info.LocalURL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet"}`))
	reqOK.Header.Set("x-api-key", info.APIKey)
	resp, err := hc.Do(reqOK)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("valid x-api-key /v1/messages = (%v, %v)", resp, err)
	}
	resp.Body.Close()
	if seenKey != "" || seenAuth != "" || seenPath != "/proxy/8000/v1/messages" {
		t.Fatalf("upstream headers/path leaked or mismatched: x-api-key=%q auth=%q path=%q", seenKey, seenAuth, seenPath)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	res, err := harness.Configure("claude", info)
	if err != nil || len(res) != 1 {
		t.Fatalf("Configure(claude): (%+v, %v)", res, err)
	}
	rawEnv, _ := os.ReadFile(res[0].Path)
	if !strings.Contains(string(rawEnv), "ANTHROPIC_BASE_URL="+info.LocalURL+"\n") || !strings.Contains(string(rawEnv), "ANTHROPIC_API_KEY="+info.APIKey) {
		t.Fatalf("bad claude colabgpu.env:\n%s", rawEnv)
	}
}

func TestE2EDoctorAndShellCompletions(t *testing.T) {
	cli := buildCLI(t)
	cmd := exec.Command(cli.exe, "doctor", "--json")
	cmd.Env = []string{
		"APPDATA=" + cli.appDir, "USERPROFILE=" + cli.appDir,
		"HOME=" + cli.appDir, "XDG_CONFIG_HOME=" + cli.appDir, "PATH=" + os.Getenv("PATH"),
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	if err == nil {
		t.Fatalf("expected doctor --json without auth to exit non-zero")
	}
	var report struct {
		OK     bool `json:"ok"`
		Checks []struct {
			Name, Status, Fix string
		} `json:"checks"`
	}
	if jerr := json.Unmarshal(stdout.Bytes(), &report); jerr != nil {
		t.Fatalf("parse doctor JSON (%v): %s", jerr, stdout.String())
	}
	if report.OK || len(report.Checks) < 5 || report.Checks[0].Name != "auth" || report.Checks[0].Status != "fail" {
		t.Fatalf("unexpected doctor report: %+v", report)
	}

	for _, sh := range []string{"powershell", "bash", "zsh"} {
		out, code := cli.run("", "completion", sh)
		if code != 0 || !strings.Contains(out, "colabgpu") || !strings.Contains(out, "doctor") || !strings.Contains(out, "daemon") {
			t.Fatalf("completion %s failed (%d): %s", sh, code, out)
		}
	}
}
