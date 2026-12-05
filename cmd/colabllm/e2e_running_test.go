package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/tui"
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

	running := colab.ProbeRunningRuntimes(context.Background(), rtServing.Client(), runtimes, warm)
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
		for _, want := range []string{"Running now", "A100 High-RAM", "unsloth/Qwen3.8-27B-GGUF", "no AI model serving", "https://127.0.0.1:18100/v1", "G4", "T4"} {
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

	err := preflightModel(context.Background(), srv.Client(), srv.URL, "org/gated-gguf:Q4", "")
	if err == nil || !strings.Contains(err.Error(), "accept its license") || !strings.Contains(err.Error(), "HF_TOKEN") {
		t.Fatalf("expected gated preflight error, got %v", err)
	}
	if err := preflightModel(context.Background(), srv.Client(), srv.URL, "org/gated-gguf:Q4", "hf_test123"); err != nil {
		t.Fatalf("preflight with token failed: %v", err)
	}
	if _, plain := colab.BuildBootCommand("org/gated-gguf", "", 0); strings.Contains(plain, "HF_TOKEN") {
		t.Fatalf("unexpected HF_TOKEN in plain boot cmd: %s", plain)
	}
	if _, withTok := colab.BuildBootCommand("org/gated-gguf", "hf_test123", 0); !strings.Contains(withTok, "HF_TOKEN='hf_test123'") {
		t.Fatalf("missing HF_TOKEN export in boot cmd: %s", withTok)
	}
}
