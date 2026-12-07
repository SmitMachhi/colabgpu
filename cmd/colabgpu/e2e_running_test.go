package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2ERunningComputeAndModels(t *testing.T) {
	rtServing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "tok1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/proxy/8000/v1/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"unsloth/Qwen3.8-27B-GGUF"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer rtServing.Close()

	rtIdle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer rtIdle.Close()

	runtimes := []colab.Runtime{
		{
			Name:           "projects/p/runtimes/r1",
			RuntimeSpec:    colab.RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: "A100", Shape: "SHAPE_HIGHMEM"},
			ConnectionInfo: colab.ConnectionInfo{URL: rtServing.URL, Token: "tok1"},
		},
		{
			Name:           "projects/p/runtimes/r2",
			RuntimeSpec:    colab.RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: "T4", Shape: "SHAPE_STANDARD"},
			ConnectionInfo: colab.ConnectionInfo{URL: rtIdle.URL, Token: "tok2"},
		},
	}
	warm := &colab.ProxyInfo{
		RuntimeName: "projects/p/runtimes/r1",
		Model:       "unsloth/Qwen3.8-27B-GGUF",
		GPU:         "A100",
		LocalURL:    "https://127.0.0.1:18100",
		BaseURL:     "https://127.0.0.1:18100/v1",
	}

	running := colab.ProbeRunningRuntimes(context.Background(), &colab.Client{HTTP: rtServing.Client()}, runtimes, warm)
	if len(running) != 2 {
		t.Fatalf("running len = %d, want 2", len(running))
	}
	if len(running[0].Models) != 1 || running[0].Models[0] != "unsloth/Qwen3.8-27B-GGUF" || running[0].BaseURL == "" {
		t.Fatalf("unexpected running[0]: %+v", running[0])
	}
	if len(running[1].Models) != 0 {
		t.Fatalf("unexpected models on idle runtime: %+v", running[1])
	}

	sum := tui.ComputeSummary{
		TierLabel:    "Pro+",
		CCU:          &colab.CCUInfo{CurrentBalance: 1050.2},
		Running:      running,
		EligibleGPUs: []string{"G4", "H100", "A100", "L4", "T4"},
		SelectedGPU:  "G4",
	}
	var step1, statusOut bytes.Buffer
	tui.RenderStepGPU(&step1, sum, 0, "", nil)
	tui.RenderScreen(&statusOut, sum, []catalog.ModelFit{{Model: catalog.Model{ID: "unsloth/Qwen3.8-27B-GGUF", Q4Bytes: 14_000_000_000}}}, "", 0, false)

	for name, out := range map[string]string{"step1": step1.String(), "status": statusOut.String()} {
		for _, want := range []string{"Running now", "A100 High-RAM", "unsloth/Qwen3.8-27B-GGUF", "no AI model serving", "https://127.0.0.1:18100/v1", "RTX PRO 6000", "T4"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s missing %q in:\n%s", name, want, out)
			}
		}
	}
}

func TestE2EGatedPreflightAndBootToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"id":"org/gated-gguf","gated":"auto","siblings":[{"rfilename":"m-q4.gguf","size":14000000000}]}`)
	}))
	defer srv.Close()

	_, err := preflightModel(context.Background(), srv.Client(), srv.URL, "org/gated-gguf:Q4", "")
	if err == nil || !strings.Contains(err.Error(), "accept its license") || !strings.Contains(err.Error(), "HF_TOKEN") {
		t.Fatalf("expected gated preflight error, got %v", err)
	}
	if _, err := preflightModel(context.Background(), srv.Client(), srv.URL, "org/gated-gguf:Q4", "hf_test123"); err != nil {
		t.Fatalf("preflight with token failed: %v", err)
	}
	if _, plain := colab.BuildBootCommand("org/gated-gguf", "", 0); strings.Contains(plain, "HF_TOKEN") {
		t.Fatalf("unexpected HF_TOKEN in plain boot cmd: %s", plain)
	}
	if _, withTok := colab.BuildBootCommand("org/gated-gguf", "hf_test123", 0); !strings.Contains(withTok, "HF_TOKEN='hf_test123'") {
		t.Fatalf("missing HF_TOKEN export in boot cmd: %s", withTok)
	}
}

func TestE2EPortProxyTokenAuth(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"gpu-l4-test123","port":8080}`))
	jwt8080 := "hdr." + claims + ".sig"

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tun/m/runtime-proxy-token":
			if r.URL.Query().Get("endpoint") != "gpu-l4-test123" || r.URL.Query().Get("port") != "8000" {
				http.Error(w, "bad query", http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, ")]}'\n"+`{"token":"port8000-tok","tokenExpiresInSeconds":3600,"url":"`+srvURL+`"}`)
		case "/v1/models":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "port8000-tok" {
				http.Error(w, "wrong port token", http.StatusForbidden)
				return
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"unsloth/Qwen3.8-27B-GGUF"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cl := &colab.Client{TunnelURL: srv.URL, Token: "oauth-tok", HTTP: srv.Client()}
	rt := colab.Runtime{
		Name:           "runtimes/r1",
		RuntimeSpec:    colab.RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: "L4"},
		ConnectionInfo: colab.ConnectionInfo{URL: "https://8080-gpu-l4-test123-c.prod.r.colab.dev", Token: jwt8080},
	}
	if ep := colab.ExtractEndpoint(rt.ConnectionInfo); ep != "gpu-l4-test123" {
		t.Fatalf("ExtractEndpoint = %q", ep)
	}
	running := colab.ProbeRunningRuntimes(context.Background(), cl, []colab.Runtime{rt}, nil)
	if len(running) != 1 || len(running[0].Models) != 1 || running[0].Models[0] != "unsloth/Qwen3.8-27B-GGUF" {
		t.Fatalf("port-8000 probe failed: %+v", running)
	}
}
