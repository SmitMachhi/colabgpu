package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2ESmartVRAMGPUOrderAndQuantPicker(t *testing.T) {
	all := []string{"G4", "H100", "A100", "L4", "T4"}
	if got := catalog.OrderGPUsForModel(all, 6_000_000_000); !reflect.DeepEqual(got, []string{"T4", "L4", "A100", "H100", "G4"}) {
		t.Fatalf("6GB order = %v, want T4 first", got)
	}
	if got := catalog.OrderGPUsForModel(all, 17_000_000_000); !reflect.DeepEqual(got, []string{"L4", "A100", "H100", "G4", "T4"}) {
		t.Fatalf("17GB order = %v, want L4 first", got)
	}
	if got := catalog.OrderGPUsForModel(all, 94_000_000_000); !reflect.DeepEqual(got, all) {
		t.Fatalf("94GB offload order = %v, want strongest first %v", got, all)
	}
	stAll := colab.AccountStatus{EligibleGPUs: all}
	if _, cands, berr := buildAttempts("auto", stAll, 34_200_000_000); berr != nil || !reflect.DeepEqual(cands, []string{"A100", "H100", "G4"}) {
		t.Fatalf("34.2GB auto candidates = (%v, %v), want [A100 H100 G4]", cands, berr)
	}
	if _, cands, berr := buildAttempts("auto", stAll, 94_000_000_000); berr != nil || !reflect.DeepEqual(cands, []string{"G4", "H100", "A100"}) {
		t.Fatalf("94GB auto candidates = (%v, %v), want [G4 H100 A100]", cands, berr)
	}
	if _, cands, berr := buildAttempts("auto", stAll, 1); berr != nil || !reflect.DeepEqual(cands, []string{"T4", "L4", "A100", "H100", "G4"}) {
		t.Fatalf("exec need=1 auto candidates = (%v, %v), want all GPUs cheapest first", cands, berr)
	}

	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes" {
			var body struct {
				RuntimeSpec colab.RuntimeSpecKey `json:"runtimeSpec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			requested = append(requested, body.RuntimeSpec.Accelerator)
			_, _ = io.WriteString(w, `{"name":"projects/p/runtimes/l4-picked","connectionInfo":{"url":"https://x.r.colab.dev","token":"tok"}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "t", HTTP: srv.Client()}
	st := colab.AccountStatus{
		EligibleGPUs: all,
		Specs: []colab.UnlockedSpec{
			{Variant: "VARIANT_GPU", Accelerator: "G4", Shapes: []string{"SHAPE_STANDARD"}},
			{Variant: "VARIANT_GPU", Accelerator: "L4", Shapes: []string{"SHAPE_STANDARD"}},
		},
	}
	var prog bytes.Buffer
	_, pickedGPU, _, err := provisionWithWait(context.Background(), cl, "auto", st, 17_000_000_000, false, 0, &prog, nil)
	if err != nil || pickedGPU != "L4" || len(requested) != 1 || requested[0] != "L4" {
		t.Fatalf("auto 17GB picked=(%q, req=%q, err=%v), want L4", pickedGPU, requested, err)
	}

	_, bootCmd := colab.BuildBootCommand("org/model", "", 0)
	b64Start := strings.Index(bootCmd, "b64decode('") + len("b64decode('")
	b64End := strings.Index(bootCmd[b64Start:], "'") + b64Start
	pyBytes, err := base64.StdEncoding.DecodeString(bootCmd[b64Start:b64End])
	if err != nil {
		t.Fatalf("decode embedded boot_llama.py: %v", err)
	}
	py := string(pyBytes)
	for _, want := range []string{"vram_bytes * 0.80", "stop_existing_server", "/tmp/colabgpu_llama.pid"} {
		if !strings.Contains(py, want) {
			t.Fatalf("boot_llama.py missing %q", want)
		}
	}
}

func TestE2EHotSwapModelAndLiveCostMeter(t *testing.T) {
	cli := buildCLI(t)
	t.Setenv("APPDATA", cli.appDir)
	t.Setenv("HOME", cli.appDir)
	t.Setenv("XDG_CONFIG_HOME", cli.appDir)

	var mu sync.Mutex
	var stdinGot string
	var polls, created, deleted atomic.Int32
	var srvURL string
	srv := startHotSwapMockServer(t, &mu, &stdinGot, &polls, &created, &deleted, &srvURL)
	defer srv.Close()
	srvURL = srv.URL

	cl := &colab.Client{BaseURL: srvURL, TunnelURL: srvURL, Token: "oauth", HTTP: srv.Client()}
	rt := colab.Runtime{
		Name: "projects/p/runtimes/l4-hot",
		RuntimeSpec: colab.RuntimeSpecKey{
			Variant: "VARIANT_GPU", Accelerator: "L4", Shape: "SHAPE_STANDARD",
		},
		ConnectionInfo: colab.ConnectionInfo{URL: srvURL, Token: "rt-tok"},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := upOptions{model: "org/new-model", gpuMode: "L4", port: 0, idle: time.Minute, ttl: time.Minute}
	h, err := finalizeManagedRuntime(ctx, cancel, cl, rt, opts, "L4", "SHAPE_STANDARD", srv.Client(), io.Discard, true)
	if err != nil {
		t.Fatalf("finalizeManagedRuntime swap: %v", err)
	}
	if created.Load() != 0 || deleted.Load() != 0 || polls.Load() < 3 {
		t.Fatalf("created=%d deleted=%d polls=%d (must reuse VM and wait for new model)", created.Load(), deleted.Load(), polls.Load())
	}
	if h.info.Balance != 1049.7 || h.info.BurnRate != 2.7 {
		t.Fatalf("live CCU = (%v, %v), want (1049.7, 2.7)", h.info.Balance, h.info.BurnRate)
	}

	var step3, serveOut bytes.Buffer
	tui.RenderDeployed(&step3, h.info, 2, "", "")
	if err := printServeReady(&serveOut, h.info, false, false); err != nil {
		t.Fatalf("printServeReady: %v", err)
	}
	for _, needle := range []string{"2.7 CU/hr · ~389h left (1049.7 CU)", "Switch model on this GPU"} {
		if !strings.Contains(step3.String(), needle) {
			t.Fatalf("Step 3 missing %q:\n%s", needle, step3.String())
		}
	}
	if strings.Contains(step3.String(), "\x1b[2J") {
		t.Fatalf("Step 3 emitted forbidden ESC[2J")
	}
	if !strings.Contains(serveOut.String(), "2.7 CU/hr · ~389h left (1049.7 CU)") {
		t.Fatalf("--serve output missing live Cost line:\n%s", serveOut.String())
	}
	if got := tui.FormatCostLine(1049.7, 0); got != "1049.7 CU available" {
		t.Fatalf("FormatCostLine(rate=0) = %q", got)
	}
	if got := tui.FormatCostLine(0, 0); got != "" {
		t.Fatalf("FormatCostLine(0, 0) = %q, want empty", got)
	}
}

func startHotSwapMockServer(t *testing.T, mu *sync.Mutex, stdinGot *string, polls, created, deleted *atomic.Int32, srvURL *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			created.Add(1)
			http.Error(w, "must not create on hot-swap", http.StatusInternalServerError)
		case r.Method == http.MethodDelete:
			deleted.Add(1)
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/tun/m/ccu-info":
			_, _ = io.WriteString(w, ")]}'\n"+`{"currentBalance":1049.7,"consumptionRateHourly":2.7,"eligibleGpus":["L4"]}`)
		case r.URL.Path == "/tun/m/runtime-proxy-token":
			_, _ = io.WriteString(w, ")]}'\n"+`{"token":"p8000","tokenExpiresInSeconds":3600,"url":"`+*srvURL+`"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/terminals":
			_, _ = io.WriteString(w, `{"name":"1"}`)
		case strings.HasPrefix(r.URL.Path, "/terminals/websocket/"):
			handleMockWS(w, r, mu, stdinGot)
		case r.URL.Path == "/api/contents/tmp/colabgpu.log":
			_, _ = io.WriteString(w, `{"content":"[colabgpu:progress] {\"stage\":\"load\",\"detail\":\"Swapping...\"}"}`)
		case r.URL.Path == "/proxy/8000/v1/models":
			if polls.Add(1) < 3 {
				_, _ = io.WriteString(w, `{"data":[{"id":"org/old-model"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"org/new-model"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
}
