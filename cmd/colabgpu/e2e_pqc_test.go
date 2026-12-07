package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

func TestE2EPQCProxyOpenCodeAndStop(t *testing.T) {
	cli := buildCLI(t)
	mock := startMockUpstream(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt := colab.Runtime{
		Name:           "projects/test/runtimes/r1",
		ConnectionInfo: colab.ConnectionInfo{URL: mock.URL, Token: "rt-secret"},
	}
	seed := colab.ProxyInfo{
		Model: "unsloth/Qwen3.8-27B-GGUF", RemoteModel: "unsloth/Qwen3.8-27B-GGUF",
		GPU: "G4", Shape: "SHAPE_STANDARD", RuntimeName: rt.Name, UseSubpathProxy: true, StartedAt: time.Now(),
	}
	info, err := colab.StartProxy(ctx, nil, rt, seed, cli.stateDir(), 0, time.Minute, time.Minute, cancel)
	if err != nil {
		t.Fatalf("StartProxy: %v", err)
	}
	port := strings.TrimPrefix(info.LocalURL, "https://127.0.0.1:")

	assertPQCHandshakeAndGuards(t, info)
	assertBinaryOverPQC(t, cli, port, info.Model)

	if out, code := cli.run("", "stop", "--port", port); code != 0 || !strings.Contains(out, "Stopped local PQC proxy") {
		t.Fatalf("colabgpu stop = (%d, %q)", code, out)
	}
	if _, ok := colab.LoadSession(cli.stateDir()); ok {
		t.Fatal("session.json still exists after stop")
	}
}

func startMockUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "rt-secret" {
			http.Error(w, "missing runtime token", http.StatusForbidden)
			return
		}
		if r.URL.Path != "/proxy/8000/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func assertPQCHandshakeAndGuards(t *testing.T, info colab.ProxyInfo) {
	t.Helper()
	conn, err := tls.Dial("tcp", strings.TrimPrefix(info.LocalURL, "https://"), pqc.ClientTLSConfig("127.0.0.1", info.CACertPath))
	if err != nil {
		t.Fatalf("PQC TLS dial: %v", err)
	}
	cs := conn.ConnectionState()
	conn.Close()
	if cs.Version != tls.VersionTLS13 || cs.CurveID != tls.X25519MLKEM768 {
		t.Fatalf("TLS negotiated version=%#x curve=%v, want TLS1.3+X25519MLKEM768", cs.Version, cs.CurveID)
	}
	if cs.PeerCertificates[0].SignatureAlgorithm != x509.ECDSAWithSHA384 {
		t.Fatalf("leaf sig=%v, want ECDSAWithSHA384", cs.PeerCertificates[0].SignatureAlgorithm)
	}
	hc := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 3*time.Second)
	if resp, err := hc.Get(info.LocalURL + "/_colabgpu/health"); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthed health status=%v err=%v, want 401", respStatus(resp), err)
	}
	req, _ := http.NewRequest(http.MethodGet, info.LocalURL+"/_colabgpu/health", nil)
	req.Header.Set("Authorization", "Bearer "+info.APIKey)
	req.Header.Set("Origin", "https://evil.example")
	if resp, err := hc.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("evil origin status=%v err=%v, want 403", respStatus(resp), err)
	}
}

func assertBinaryOverPQC(t *testing.T, cli testCLI, port, model string) {
	t.Helper()
	if out, code := cli.run("", model, "--port", port, "hi"); code != 0 || !strings.Contains(out, "OK") {
		t.Fatalf("direct PQC prompt = (%d, %q)", code, out)
	}
	if out, code := cli.run("{\"id\":\"1\",\"prompt\":\"hi\"}\n", model, "--port", port, "--json"); code != 0 || !strings.Contains(out, `"text":"OK"`) {
		t.Fatalf("JSONL PQC batch = (%d, %q)", code, out)
	}
	if out, code := cli.run("", "other/Model-GGUF", "--port", port, "hi"); code != 1 || !strings.Contains(out, "already serving") {
		t.Fatalf("wrong model must reject warm proxy reuse, got (%d, %q)", code, out)
	}
}

func TestE2ECapacityAndGPUOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/subscription":
			_, _ = io.WriteString(w, `{"tier":"SUBSCRIPTION_TIER_PRO_PLUS"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimespecs":
			_, _ = io.WriteString(w, `{"runtimeSpecs":[
				{"key":{"variant":"VARIANT_GPU","accelerator":"T4","shape":"SHAPE_STANDARD"},"eligible":true},
				{"key":{"variant":"VARIANT_GPU","accelerator":"A100","shape":"SHAPE_HIGHMEM"},"eligible":true},
				{"key":{"variant":"VARIANT_GPU","accelerator":"A100","shape":"SHAPE_STANDARD"},"eligible":true},
				{"key":{"variant":"VARIANT_GPU","accelerator":"L4","shape":"SHAPE_STANDARD"},"eligible":true},
				{"key":{"variant":"VARIANT_GPU","accelerator":"H100","shape":"SHAPE_STANDARD"},"eligible":true},
				{"key":{"variant":"VARIANT_GPU","accelerator":"G4","shape":"SHAPE_STANDARD"},"eligible":true}
			]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes":
			_, _ = io.WriteString(w, `{}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			http.Error(w, "CreateAssignment: generic::resource_exhausted: assignWithRetry: after 1 retries: context deadline exceeded", http.StatusTooManyRequests)
		default:
			_, _ = io.WriteString(w, `)]}'`+"\n"+`{"currentBalance":100}`)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "t", HTTP: srv.Client()}
	st, err := cl.FetchAccountStatus(context.Background())
	if err != nil {
		t.Fatalf("FetchAccountStatus: %v", err)
	}
	wantOrder := []string{"G4", "H100", "A100", "L4", "T4"}
	if !reflect.DeepEqual(st.EligibleGPUs, wantOrder) {
		t.Fatalf("EligibleGPUs = %v, want %v", st.EligibleGPUs, wantOrder)
	}
	var prog bytes.Buffer
	_, _, _, err = provisionWithWait(context.Background(), cl, "A100", st, 0, false, 0, &prog, nil)
	if !errors.Is(err, errGPUBusy) || !strings.Contains(err.Error(), "at capacity on Google Colab") || strings.Contains(err.Error(), "generic::resource_exhausted") {
		t.Fatalf("unexpected capacity error: %v", err)
	}
	if n := strings.Count(prog.String(), "trying next option"); n != 1 {
		t.Fatalf("trying next option count = %d (want 1); output:\n%s", n, prog.String())
	}
}

func TestE2EPiAgentConfigPropsTrustAndLaunch(t *testing.T) {
	propsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/props" || r.Header.Get("Authorization") != "Bearer sk-pi" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"default_generation_settings":{"n_ctx":65536}}`)
	}))
	defer propsSrv.Close()

	if got := piagent.ProbeContextSize(context.Background(), propsSrv.Client(), propsSrv.URL, "sk-pi"); got != 65536 {
		t.Fatalf("ProbeContextSize = %d, want 65536", got)
	}
	slotsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_, _ = io.WriteString(w, `{}`)
		case "/slots":
			_, _ = io.WriteString(w, `[{"id":0,"n_ctx":32768}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer slotsSrv.Close()
	if got := piagent.ProbeContextSize(context.Background(), slotsSrv.Client(), slotsSrv.URL, "sk-pi"); got != 32768 {
		t.Fatalf("ProbeContextSize /slots fallback = %d, want 32768", got)
	}

	tmp := t.TempDir()
	modelsPath := filepath.Join(tmp, "models.json")
	_ = os.WriteFile(modelsPath, []byte(`{"providers":{"existing":{"baseUrl":"http://x"}}}`), 0600)
	info := colab.ProxyInfo{
		Model: "unsloth/Qwen4-35B-A3B-GGUF:Q4_K_M", GPU: "L4",
		BaseURL: "https://127.0.0.1:18100/v1", APIKey: "sk-pi",
		CACertPath: filepath.Join(tmp, "ca.pem"), ContextSize: 65536,
	}
	if _, err := piagent.Configure(modelsPath, info); err != nil {
		t.Fatalf("piagent.Configure valid: %v", err)
	}
	raw, _ := os.ReadFile(modelsPath)
	var doc struct {
		Providers map[string]struct {
			BaseURL string         `json:"baseUrl"`
			API     string         `json:"api"`
			Compat  map[string]any `json:"compat"`
			Models  []struct {
				ID            string `json:"id"`
				ContextWindow int    `json:"contextWindow"`
				MaxTokens     int    `json:"maxTokens"`
			} `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode models.json: %v", err)
	}
	cg := doc.Providers["colabgpu"]
	if _, ok := doc.Providers["existing"]; !ok || cg.API != "openai-completions" || cg.Compat["thinkingFormat"] != "qwen-chat-template" || len(cg.Models) != 1 || cg.Models[0].ID != "unsloth/Qwen4-35B-A3B-GGUF" || cg.Models[0].ContextWindow != 65536 || cg.Models[0].MaxTokens != 16384 {
		t.Fatalf("unexpected pi models.json: %+v", doc)
	}

	smallPath := filepath.Join(tmp, "small.json")
	infoSmall := info
	infoSmall.ContextSize = 4096
	if _, err := piagent.Configure(smallPath, infoSmall); err != nil {
		t.Fatalf("piagent.Configure 4096 ctx: %v", err)
	}
	if b, _ := os.ReadFile(smallPath); !strings.Contains(string(b), `"maxTokens": 1024`) {
		t.Fatalf("4096 ContextSize must clamp maxTokens to 1024: %s", b)
	}

	noCtxPath := filepath.Join(tmp, "noctx.json")
	infoZero := info
	infoZero.ContextSize = 0
	if _, err := piagent.Configure(noCtxPath, infoZero); err != nil {
		t.Fatalf("piagent.Configure zero ctx: %v", err)
	}
	if b, _ := os.ReadFile(noCtxPath); strings.Contains(string(b), "contextWindow") {
		t.Fatalf("zero ContextSize should omit contextWindow: %s", b)
	}

	bad := filepath.Join(tmp, "bad.json")
	_ = os.WriteFile(bad, []byte(`{bad`), 0600)
	if _, err := piagent.Configure(bad, info); err == nil {
		t.Fatal("piagent.Configure must refuse invalid JSON")
	}

	rc := filepath.Join(tmp, ".zshrc")
	if ok, _ := piagent.PersistShellProfile(rc, info.CACertPath); !ok {
		t.Fatal("first PersistShellProfile should append")
	}
	if ok, _ := piagent.PersistShellProfile(rc, info.CACertPath); ok {
		t.Fatal("second PersistShellProfile must be idempotent")
	}
	cmd := piagent.BuildPiCmd("pi", info)
	wantArgs := []string{"pi", "--no-extensions", "--no-skills", "--no-prompt-templates", "--thinking", "off", "--provider", "colabgpu", "--model", "unsloth/Qwen4-35B-A3B-GGUF"}
	if !reflect.DeepEqual(cmd.Args, wantArgs) {
		t.Fatalf("BuildPiCmd Args = %v, want %v", cmd.Args, wantArgs)
	}
	if rc := piagent.RunCommand(info.Model); !strings.Contains(rc, "--thinking off") {
		t.Fatalf("RunCommand missing --thinking off: %q", rc)
	}
	foundEnv := false
	for _, e := range cmd.Env {
		if e == "NODE_EXTRA_CA_CERTS="+info.CACertPath {
			foundEnv = true
		}
	}
	if !foundEnv {
		t.Fatalf("BuildPiCmd Env missing NODE_EXTRA_CA_CERTS=%s", info.CACertPath)
	}
}

func respStatus(r *http.Response) int {
	if r == nil {
		return 0
	}
	r.Body.Close()
	return r.StatusCode
}
