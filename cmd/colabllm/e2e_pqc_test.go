package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/opencode"
	"github.com/SmitMachhi/colabllm/internal/pqc"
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
	assertOpenCodeMergeAndSafety(t, cli.appDir, info)

	if out, code := cli.run("", "stop", "--port", port); code != 0 || !strings.Contains(out, "Stopped local PQC proxy") {
		t.Fatalf("colabllm stop = (%d, %q)", code, out)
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
	if resp, err := hc.Get(info.LocalURL + "/_colabllm/health"); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthed health status=%v err=%v, want 401", respStatus(resp), err)
	}
	req, _ := http.NewRequest(http.MethodGet, info.LocalURL+"/_colabllm/health", nil)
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

func assertOpenCodeMergeAndSafety(t *testing.T, tmpDir string, info colab.ProxyInfo) {
	t.Helper()
	valid := filepath.Join(tmpDir, "opencode.json")
	_ = os.WriteFile(valid, []byte(`{"provider":{"anthropic":{"name":"keep"}}}`), 0600)
	if _, err := opencode.Configure(valid, info); err != nil {
		t.Fatalf("Configure valid: %v", err)
	}
	raw, _ := os.ReadFile(valid)
	if !strings.Contains(string(raw), `"anthropic"`) || !strings.Contains(string(raw), info.BaseURL) {
		t.Fatalf("merged opencode.json missing keys: %s", raw)
	}
	bad := filepath.Join(tmpDir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{not valid json`), 0600)
	if _, err := opencode.Configure(bad, info); err == nil {
		t.Fatal("Configure should refuse overwriting invalid JSON")
	}
	still, _ := os.ReadFile(bad)
	if string(still) != `{not valid json` {
		t.Fatalf("malformed file was modified: %q", still)
	}
}

func respStatus(r *http.Response) int {
	if r == nil {
		return 0
	}
	r.Body.Close()
	return r.StatusCode
}
