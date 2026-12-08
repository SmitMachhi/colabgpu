package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2EResumeAndDetachProof(t *testing.T) {
	cli := buildCLI(t)
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"gpu-t4-warm","port":8080}`))
	jwt8080 := "h." + claims + ".s"

	var deleted, created atomic.Int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			created.Add(1)
			http.Error(w, "must not create runtime when reusing", http.StatusInternalServerError)
		case r.Method == http.MethodDelete:
			deleted.Add(1)
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/tun/m/runtime-proxy-token":
			_, _ = io.WriteString(w, ")]}'\n"+`{"token":"p8000","tokenExpiresInSeconds":3600,"url":"`+srvURL+`"}`)
		case r.URL.Path == "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"unsloth/Qwen3.8-27B-GGUF"}]}`)
		case r.URL.Path == "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}],\"timings\":{\"predicted_n\":4,\"predicted_per_second\":20.5}}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	t.Setenv("APPDATA", cli.appDir)
	t.Setenv("HOME", cli.appDir)
	t.Setenv("XDG_CONFIG_HOME", cli.appDir)
	jPath := colab.DefaultJournalPath()
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: "runtimes/kept", GPU: "T4", Model: "m", Port: 19991, Detached: true})
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: "runtimes/crashed", GPU: "T4", Model: "m", Port: 19992, Detached: false})

	cl := &colab.Client{BaseURL: srvURL, TunnelURL: srvURL, Token: "oauth", HTTP: srv.Client()}
	reaped, err := colab.ReapStale(context.Background(), cl, jPath)
	if err != nil || len(reaped) != 1 || reaped[0] != "runtimes/crashed" {
		t.Fatalf("ReapStale = (%v, %v), want [runtimes/crashed]", reaped, err)
	}
	deleted.Store(0)

	rt := colab.Runtime{
		Name: "runtimes/kept", RuntimeSpec: colab.RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: "T4", Shape: "SHAPE_HIGHMEM"},
		ConnectionInfo: colab.ConnectionInfo{URL: srvURL, Token: jwt8080},
	}
	foundRT, ready, found := findReusableRuntime(context.Background(), cl, []colab.Runtime{rt}, "unsloth/Qwen3.8-27B-GGUF", "auto", "")
	if !found || !ready || foundRT.Name != "runtimes/kept" {
		t.Fatalf("findReusableRuntime = (%q, ready=%v, found=%v)", foundRT.Name, ready, found)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var logBuf bytes.Buffer
	h, err := attachLiveRuntime(ctx, cancel, cl, foundRT, upOptions{model: "unsloth/Qwen3.8-27B-GGUF", port: 0, idle: time.Minute, ttl: time.Minute}, &logBuf)
	if err != nil || !h.reused || created.Load() != 0 {
		t.Fatalf("attachLiveRuntime err=%v reused=%v created=%d", err, h.reused, created.Load())
	}
	port := strings.TrimPrefix(h.info.LocalURL, "https://127.0.0.1:")
	if out, code := cli.run("", "unsloth/Qwen3.8-27B-GGUF", "--port", port, "hi"); code != 0 || !strings.Contains(out, "OK") {
		t.Fatalf("binary inference via reattached PQC = (%d, %q)", code, out)
	}
	h.detachFn()
	if deleted.Load() != 0 {
		t.Fatalf("detach deleted Colab runtime (%d calls)", deleted.Load())
	}
	raw, _ := os.ReadFile(filepath.Join(filepath.Dir(jPath), "journal.json"))
	if !strings.Contains(string(raw), `"detached": true`) {
		t.Fatalf("journal missing detached=true:\n%s", raw)
	}

	sum := tui.ComputeSummary{
		TierLabel: "Pro+", EligibleGPUs: []string{"G4", "H100", "A100", "L4", "T4"},
		Running: []colab.RunningRuntime{{RuntimeName: "runtimes/kept", GPU: "T4", Models: []string{"unsloth/Qwen3.8-27B-GGUF"}}},
	}
	var step1, step3 bytes.Buffer
	tui.RenderStepGPU(&step1, sum, 0, "", nil)
	tui.RenderDeployed(&step3, h.info, 0, "", "")
	if !strings.Contains(step1.String(), "Resume T4") || !strings.Contains(step1.String(), "16 GB") || !strings.Contains(step1.String(), "━") {
		t.Fatalf("Step 1 must show Resume first & all GPUs with capacity bars:\n%s", step1.String())
	}
	if !strings.Contains(step3.String(), "Close app & keep GPU warm") || !strings.Contains(step3.String(), "Stop & delete GPU") {
		t.Fatalf("Step 3 missing detach/stop options:\n%s", step3.String())
	}
}
