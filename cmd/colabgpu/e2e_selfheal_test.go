package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2EFirstPrinciplesGGUFFilterAndBootSelfHeal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{
			"id": "AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF",
			"gguf": {"total": 35000000000},
			"siblings": [
				{"rfilename": "Qwen4-35B-A3B-Uncensored-LoRA.gguf", "size": 110000000},
				{"rfilename": "mystery-patch-Q4_K_M.gguf", "size": 150000000},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-IQ2_XS.gguf", "size": 24230000000},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-Q4_K_M.gguf", "size": 38580000000},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-Q8_0-00001-of-00002.gguf", "size": 44910000000},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-Q8_0-00002-of-00002.gguf", "size": 15080000000},
				{"rfilename": "mmproj-Qwen4-35B-A3B-BF16.gguf", "size": 900000000}
			]
		}`)
	}))
	defer srv.Close()

	eligible := []string{"G4", "H100", "A100", "L4", "T4"}
	fit, gpu, qLbl, sz, err := hf.ResolveRepoForGPU(context.Background(), srv.Client(), srv.URL, "AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF", "auto", eligible, nil)
	if err != nil || gpu != "A100" || qLbl != "Q8_0" || sz != 59_990_000_000 || fit.Model.Q4Bytes != 38_580_000_000 {
		t.Fatalf("auto resolve = (gpu=%q q=%q sz=%d q4=%d err=%v), want A100 Q8_0 59.99GB (q4=38.58GB)", gpu, qLbl, sz, fit.Model.Q4Bytes, err)
	}
	for _, g := range []string{"L4", "T4"} {
		if _, _, gotQ, gotSz, rerr := hf.ResolveRepoForGPU(context.Background(), srv.Client(), srv.URL, "AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF", g, eligible, nil); rerr != nil || gotSz < 20_000_000_000 {
			t.Fatalf("%s selected aux/patch (%q, %d, err=%v)", g, gotQ, gotSz, rerr)
		}
	}

	_, bootCmd := colab.BuildBootCommand("org/model", "", 0)
	s := strings.Index(bootCmd, "b64decode('") + len("b64decode('")
	e := strings.Index(bootCmd[s:], "'") + s
	pyBytes, err := base64.StdEncoding.DecodeString(bootCmd[s:e])
	if err != nil {
		t.Fatalf("decode boot_llama.py: %v", err)
	}
	py := string(pyBytes)
	for _, want := range []string{"is_runnable_gguf", "general.type", "-lora", "* 0.05", "Self-healing:", "tar_filter", "fit_cands", "vram_bytes + mem_avail - 2_000_000_000", "usable mem", `"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"`, `"--cpu-moe", "-c", "0"`, `"-np", str(max(1, parallel))`} {
		if !strings.Contains(py, want) {
			t.Fatalf("boot_llama.py missing %q", want)
		}
	}
	if strings.Index(py, `"-c", "0"`) > strings.Index(py, `"-c", str(ctx_len)`) {
		t.Fatal("boot_llama.py must try native -c 0 before fixed ctx_len")
	}
	if !strings.Contains(strings.ReplaceAll(py, `\"`, `"`), `"ctx":131072`) {
		t.Fatalf("BuildBootCommand must default to 131072 ctx: %s", py)
	}
	if strings.Index(py, "fit_cands") > strings.Index(py, "srv, libs = ensure_llama_server(mount") {
		t.Fatal("boot_llama.py must check fit_cands before ensure_llama_server")
	}
}

func TestE2ERustStyleDiagnosticsHumanAndAgentJSON(t *testing.T) {
	crash := errors.New("remote boot failed:\nkey not found in model: qwen4exp.context_length\nfailed to load model, '/content/colabgpu_models/Qwen4-35B-A3B-Uncensored-LoRA.gguf'")
	d := diagnoseError(crash, []string{"AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF", "-g", "H100", "--serve"})
	if d.Code != "E0302" || !d.Retryable || !strings.Contains(d.Location, "LoRA.gguf") || !strings.Contains(d.Cause, "qwen4exp.context_length") || !strings.Contains(d.NextCommand, ":Q4_K_M") {
		t.Fatalf("bad E0302 diag: %+v", d)
	}
	var human, js bytes.Buffer
	writeDiagnostic(&human, d, false)
	writeDiagnostic(&js, d, true)
	for _, want := range []string{"error[E0302]", "--> /content/colabgpu_models/", "= help:", "= fix:"} {
		if !strings.Contains(human.String(), want) {
			t.Fatalf("human diag missing %q:\n%s", want, human.String())
		}
	}
	var parsed Diagnostic
	if err := json.Unmarshal(js.Bytes(), &parsed); err != nil || parsed.Code != "E0302" || parsed.NextCommand == "" {
		t.Fatalf("invalid JSON diag: err=%v raw=%s", err, js.String())
	}

	cases := []struct {
		err       error
		wantCode  string
		wantRetry bool
	}{
		{auth.ErrNotAuthenticated, "E0101", false},
		{errGPUBusy, "E0201", true},
		{errors.New("repo is gated — set HF_TOKEN"), "E0301", false},
		{errors.New("unknown model architecture: 'glm5next'"), "E0303", true},
		{errors.New("GGUF size (157 GB) exceeds VRAM (80 GB) + RAM (50 GB)"), "E0304", true},
		{errors.New("remote boot failed: GGUF size (34.2 GB) exceeds VM limits (253.0 GB disk, 28.6 GB mem)"), "E0304", true},
	}
	for _, tc := range cases {
		got := diagnoseError(tc.err, []string{"org/m"})
		if got.Code != tc.wantCode || got.Retryable != tc.wantRetry {
			t.Fatalf("diagnose(%v) = (%s, retry=%v), want (%s, retry=%v)", tc.err, got.Code, got.Retryable, tc.wantCode, tc.wantRetry)
		}
	}

	cli := buildCLI(t)
	if out, code := cli.run("", "status", "--json"); code != 2 || !strings.Contains(out, `"error_code":"E0101"`) || !strings.Contains(out, `"retryable":false`) {
		t.Fatalf("live binary unauth JSON diag = (%d, %q)", code, out)
	}
}

func TestE2EAutoProvisionSelfHealingHealthAndCountdown(t *testing.T) {
	hp := filepath.Join(t.TempDir(), "gpu_health.json")
	catalog.RecordGPUOutcome(hp, "A100", false)
	catalog.RecordGPUOutcome(hp, "A100", false)
	catalog.RecordGPUOutcome(hp, "H100", false)
	h := catalog.LoadHealth(hp)
	ranked := catalog.RankByHealth([]string{"A100", "H100", "G4"}, h, time.Now().UTC())
	if !reflect.DeepEqual(ranked, []string{"G4", "H100", "A100"}) {
		t.Fatalf("RankByHealth with streaks = %v, want [G4 H100 A100]", ranked)
	}
	catalog.RecordGPUOutcome(hp, "A100", true)
	healed := catalog.RankByHealth([]string{"A100", "H100", "G4"}, catalog.LoadHealth(hp), time.Now().UTC())
	if !reflect.DeepEqual(healed, []string{"A100", "G4", "H100"}) {
		t.Fatalf("RankByHealth after A100 recovery = %v, want [A100 G4 H100]", healed)
	}
	decayed := catalog.RankByHealth([]string{"A100", "H100", "G4"}, h, time.Now().UTC().Add(16*time.Minute))
	if !reflect.DeepEqual(decayed, []string{"A100", "H100", "G4"}) {
		t.Fatalf("RankByHealth after decay = %v, want original fit order", decayed)
	}

	var mu sync.Mutex
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes" {
			var body struct {
				RuntimeSpec colab.RuntimeSpecKey `json:"runtimeSpec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			requested = append(requested, body.RuntimeSpec.Accelerator)
			n := len(requested)
			mu.Unlock()
			if n <= 3 {
				http.Error(w, "CreateAssignment: generic::resource_exhausted", http.StatusTooManyRequests)
				return
			}
			_, _ = io.WriteString(w, `{"name":"projects/p/runtimes/r-auto","connectionInfo":{"url":"https://x.r.colab.dev","token":"t"}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	hpAuto := filepath.Join(t.TempDir(), "auto_health.json")
	st := colab.AccountStatus{
		EligibleGPUs: []string{"G4", "H100", "A100"},
		Specs: []colab.UnlockedSpec{
			{Accelerator: "G4", Shapes: []string{"SHAPE_STANDARD"}},
			{Accelerator: "H100", Shapes: []string{"SHAPE_STANDARD"}},
			{Accelerator: "A100", Shapes: []string{"SHAPE_STANDARD"}},
		},
	}
	var events []ProvisionEvent
	var prog bytes.Buffer
	rt, gpu, _, err := provisionWithWaitEvents(context.Background(), &colab.Client{BaseURL: srv.URL, Token: "t", HTTP: srv.Client()}, "auto", st, 94_000_000_000, true, 10*time.Millisecond, hpAuto, &prog, nil, func(ev ProvisionEvent) {
		events = append(events, ev)
	})
	if err != nil || gpu != "G4" || rt.Name != "projects/p/runtimes/r-auto" {
		t.Fatalf("provisionWithWaitEvents = (%+v, %q, %v)", rt, gpu, err)
	}
	if _, err := os.Stat(hpAuto); err != nil {
		t.Fatalf("expected health file saved at %s: %v", hpAuto, err)
	}
	var sawBusy, sawPause, sawAcq, sawOptimistic bool
	var pauseEv ProvisionEvent
	view := tui.DeployView{Model: "org/m", GPU: "auto", StartedAt: time.Now()}
	for _, ev := range events {
		applyProvisionMsg(&view, ev)
		switch ev.Kind {
		case "try":
			if ev.NextGPU != "" {
				var activeFrame bytes.Buffer
				tui.RenderDeploy(&activeFrame, view)
				at := activeFrame.String()
				if strings.Contains(at, "Trying ") && strings.Contains(at, "next:") && !strings.Contains(at, "Negotiating PQC tunnel keys") && !strings.Contains(at, "SHAPE_STANDARD") {
					sawOptimistic = true
				}
			}
		case "busy":
			sawBusy = true
		case "pause":
			sawPause = true
			pauseEv = ev
		case "acquired":
			sawAcq = true
		}
	}
	if !sawBusy || !sawPause || !sawAcq || !sawOptimistic || pauseEv.NextGPU == "" {
		t.Fatalf("missing optimistic/try/busy/pause/acquired events (opt=%v): %+v", sawOptimistic, events)
	}

	view.Step = 1
	view.NextRetryAt = time.Now().Add(7 * time.Second)
	view.PauseTotal = 8 * time.Second
	view.NextGPU = "RTX PRO 6000 Standard"
	view.Round = 1
	var frame bytes.Buffer
	tui.RenderDeploy(&frame, view)
	txt := frame.String()
	for _, want := range []string{"busy -> trying", "pausing", "continuing on", "RTX PRO 6000", "round 2", "Acquired"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("RenderDeploy missing %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "\x1b[2J") {
		t.Fatal("RenderDeploy emitted forbidden ESC[2J")
	}

	var busyBuf, sink bytes.Buffer
	tui.RenderGPUBusy(&busyBuf, "G4", "org/model", 0)
	btxt := busyBuf.String()
	for _, want := range []string{"RTX PRO 6000 is busy on Colab", "Keep trying RTX PRO 6000 until available", "Switch to Auto", "Pick a different GPU"} {
		if !strings.Contains(btxt, want) {
			t.Fatalf("RenderGPUBusy missing %q:\n%s", want, btxt)
		}
	}
	if strings.Contains(btxt, "G4") || strings.Contains(btxt, "\x1b[2J") {
		t.Fatalf("RenderGPUBusy leaked raw G4 or ESC[2J:\n%s", btxt)
	}
	if got := tui.PromptGPUBusy(strings.NewReader("\r"), &sink, "G4", "org/model"); got != tui.BusyKeepTrying {
		t.Fatalf("PromptGPUBusy Enter = %v, want BusyKeepTrying", got)
	}
	if got := tui.PromptGPUBusy(&sliceReader{chunks: []string{"\x1b[B", "\r"}}, &sink, "G4", "org/model"); got != tui.BusySwitchAuto {
		t.Fatalf("PromptGPUBusy Down+Enter = %v, want BusySwitchAuto", got)
	}
	if got := tui.PromptGPUBusy(&sliceReader{chunks: []string{"\x1b[B", "\x1b[B", "\r"}}, &sink, "G4", "org/model"); got != tui.BusyPickOther {
		t.Fatalf("PromptGPUBusy 2xDown+Enter = %v, want BusyPickOther", got)
	}
	if got := tui.PromptGPUBusy(strings.NewReader("\x1b"), &sink, "G4", "org/model"); got != tui.BusyPickOther {
		t.Fatalf("PromptGPUBusy Esc = %v, want BusyPickOther", got)
	}
	if errMsg := busySummaryErr([]string{"G4"}, true, nil).Error(); !strings.Contains(errMsg, "RTX PRO 6000") || strings.Contains(errMsg, "G4") {
		t.Fatalf("busySummaryErr leaked G4 or missed RTX PRO 6000: %q", errMsg)
	}
}
