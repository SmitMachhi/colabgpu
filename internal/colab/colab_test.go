package colab

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestFetchAccountStatusAndLifecycle(t *testing.T) {
	var deleted string
	pollCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-1" || r.Header.Get("x-goog-user-project") != "my-proj" {
			t.Errorf("missing auth/project headers: %v", r.Header)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/subscription":
			_, _ = w.Write([]byte(`{"name":"subscription","tier":"SUBSCRIPTION_TIER_PRO"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimespecs":
			_, _ = w.Write([]byte(`{"runtimeSpecs":[
				{"key":{"variant":"VARIANT_GPU","accelerator":"T4","shape":"SHAPE_STANDARD"},"eligible":true},
				{"key":{"variant":"VARIANT_GPU","accelerator":"G4","shape":"SHAPE_STANDARD"},"eligible":true},
				{"key":{"variant":"VARIANT_GPU","accelerator":"H100","shape":"SHAPE_STANDARD"},"eligible":false},
				{"key":{"variant":"VARIANT_TPU","accelerator":"V5E1","shape":"SHAPE_STANDARD"},"eligible":true}
			]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes":
			_, _ = w.Write([]byte(`{"runtimes":[{"name":"runtimes/rt-1"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			_, _ = w.Write([]byte(`{"name":"operations/op-1","done":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/operations/op-1":
			pollCount++
			_, _ = w.Write([]byte(`{"name":"operations/op-1","done":true,"response":{"name":"runtimes/rt-2","connectionInfo":{"url":"https://rt.example","token":"px-tok"}}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1beta/runtimes/rt-2":
			deleted = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "tok-1", QuotaProject: "my-proj", HTTP: srv.Client()}
	st, err := c.FetchAccountStatus(context.Background())
	if err != nil {
		t.Fatalf("FetchAccountStatus err: %v", err)
	}
	if st.Tier != "PRO" || !reflect.DeepEqual(st.EligibleGPUs, []string{"T4", "G4"}) || len(st.ActiveRuntimes) != 1 {
		t.Fatalf("unexpected AccountStatus: %+v", st)
	}

	rt, err := c.CreateRuntime(context.Background(), "G4")
	if err != nil || rt.Name != "runtimes/rt-2" || rt.ConnectionInfo.Token != "px-tok" || pollCount != 1 {
		t.Fatalf("CreateRuntime = (%+v, %v, polls=%d)", rt, err, pollCount)
	}
	if err := c.DeleteRuntime(context.Background(), rt.Name); err != nil || deleted != "allowMissing=true" {
		t.Fatalf("DeleteRuntime err=%v query=%q", err, deleted)
	}
}

func TestStartLocalProxyInjectsToken(t *testing.T) {
	var gotToken string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("X-Colab-Runtime-Proxy-Token")
		_, _ = io.WriteString(w, "ok-from-colab")
	}))
	defer backend.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, addr, err := StartLocalProxy(ctx, ConnectionInfo{URL: backend.URL, Token: "secret-proxy-tok"}, 0)
	if err != nil {
		t.Fatalf("StartLocalProxy err: %v", err)
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("proxy bound non-loopback addr: %s", addr)
	}
	resp, err := http.Get("http://" + addr + "/v1/models")
	if err != nil {
		t.Fatalf("GET proxy err: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok-from-colab" || gotToken != "secret-proxy-tok" {
		t.Fatalf("proxy got body=%q token=%q", string(body), gotToken)
	}
}

func TestBuildLaunchPlanAndFallback(t *testing.T) {
	vllmPlan, err := BuildLaunchPlan("qwen3-coder-70b-q4", "", 0)
	if err != nil || vllmPlan.GPU != "G4" || vllmPlan.Runner != "vLLM" || !strings.Contains(vllmPlan.RemoteCmd, "--host 127.0.0.1 --port 8000") {
		t.Fatalf("unexpected vLLM plan: %+v err=%v", vllmPlan, err)
	}
	ggufPlan, err := BuildLaunchPlan("unsloth/Qwen3-14B-GGUF", "L4", 19000)
	if err != nil || ggufPlan.GPU != "L4" || ggufPlan.Runner != "llama.cpp" || ggufPlan.LocalPort != 19000 {
		t.Fatalf("unexpected GGUF plan: %+v err=%v", ggufPlan, err)
	}
	if _, err := BuildLaunchPlan("qwen3-coder-70b-q4", "RTX4090", 0); err == nil {
		t.Fatal("expected error for unknown GPU")
	}
	if fb := FallbackGPUs("G4", []string{"T4", "L4", "A100", "G4"}, 44); !reflect.DeepEqual(fb, []string{"G4", "A100"}) {
		t.Fatalf("FallbackGPUs = %v, want [G4 A100]", fb)
	}
}
