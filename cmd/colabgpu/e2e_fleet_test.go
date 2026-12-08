package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func TestE2EConcurrentExecLeaseProtection(t *testing.T) {
	dir := t.TempDir()
	jPath := filepath.Join(dir, "journal.json")
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: "projects/p/runtimes/live-self", GPU: "G4", PID: os.Getpid()})
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: "projects/p/runtimes/live-other", GPU: "G4", PID: os.Getppid()})
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: "projects/p/runtimes/dead-worker", GPU: "A100", PID: 999999})

	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "tok", HTTP: srv.Client()}
	reaped, err := colab.ReapStale(context.Background(), cl, jPath)
	if err != nil || len(reaped) != 1 || reaped[0] != "projects/p/runtimes/dead-worker" {
		t.Fatalf("ReapStale = (%v, %v), want [dead-worker]", reaped, err)
	}
	if len(colab.ReadLeases(jPath)) != 2 {
		t.Fatalf("expected 2 live leases kept, got %+v", colab.ReadLeases(jPath))
	}

	saveExecSession(dir, execSession{RuntimeName: "projects/p/runtimes/live-other", AgentToken: "tok-other", CreatedAt: time.Now()})
	saveExecSession(dir, execSession{RuntimeName: "projects/p/runtimes/live-self", AgentToken: "tok-self", CreatedAt: time.Now()})
	if s, ok := loadExecSessionFor(dir, "projects/p/runtimes/live-other"); !ok || s.AgentToken != "tok-other" {
		t.Fatalf("session lookup failed: %+v (%v)", s, ok)
	}

	active := []colab.Runtime{{Name: "projects/p/runtimes/live-other", RuntimeSpec: colab.RuntimeSpecKey{Accelerator: "G4", Shape: "SHAPE_HIGHMEM"}}}
	if _, _, reused := matchWarmComputePaths(active, "", "G4", false, dir, jPath); reused {
		t.Fatal("must not reuse runtime actively owned by another live PID")
	}
	if _, _, reused := matchWarmComputePaths(active, "", "G4", true, dir, jPath); reused {
		t.Fatal("--new must force provisioning a fresh runtime")
	}
}

func TestE2EFleetDryRunCLI(t *testing.T) {
	cli := buildCLI(t)
	out, code := cli.run("", "exec", "-g", "2xrtx6000,1xA100", "--sync", ".", "--pull", "./out", "--max-cu", "40", "--wait", "--dry-run", "--json", "--", "uv", "run", "train.py")
	if code != 0 {
		t.Fatalf("fleet json dry-run failed (%d): %s", code, out)
	}
	var plan struct {
		Mode    string `json:"mode"`
		Workers []struct {
			ID, GPU, Pull string
			Rank          int
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(out), &plan); err != nil || plan.Mode != "exec" || len(plan.Workers) != 3 {
		t.Fatalf("unexpected fleet dry-run json (%v): %s", err, out)
	}
	if plan.Workers[0].GPU != "G4" || plan.Workers[1].GPU != "G4" || plan.Workers[2].GPU != "A100" || !strings.HasSuffix(plan.Workers[2].Pull, "w3") {
		t.Fatalf("unexpected workers plan: %+v", plan.Workers)
	}
	if txtOut, c := cli.run("", "exec", "-g", "rtx6000", "-n", "2", "--dry-run", "--", "echo", "hi"); c != 0 || !strings.Contains(txtOut, "RTX PRO 6000") || !strings.Contains(txtOut, "fleet (2 GPUs)") {
		t.Fatalf("fleet text dry-run failed (%d): %s", c, txtOut)
	}
	if _, c := cli.run("", "exec", "-g", "rtx6000", "-n", "9", "--dry-run", "--", "true"); c == 0 {
		t.Fatal("expected -n 9 to be rejected")
	}
	if _, c := cli.run("", "exec", "-g", "0xG4", "--dry-run", "--", "true"); c == 0 {
		t.Fatal("expected 0xG4 to be rejected")
	}
}

func TestE2EFleetLiveOrchestrationAndUI(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("APPDATA", cfgDir)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)

	st := startFleetMock(t)
	defer st.srv.Close()
	cl := &colab.Client{BaseURL: st.srv.URL, TunnelURL: st.srv.URL, Token: "tok", HTTP: st.srv.Client()}
	acc := colab.AccountStatus{
		Tier: "PRO_PLUS", CCU: &colab.CCUInfo{CurrentBalance: 120.0, ConsumptionRateHourly: 15.0},
		EligibleGPUs: []string{"G4", "A100"},
		Specs: []colab.UnlockedSpec{
			{Accelerator: "G4", Shapes: []string{"SHAPE_STANDARD"}},
			{Accelerator: "A100", Shapes: []string{"SHAPE_STANDARD"}},
		},
	}
	var logBuf bytes.Buffer
	opts := execJobOpts{gpuMode: "2xrtx6000,1xA100", cmdStr: "uv run train.py", wait: true, maxCU: 40, retryWait: 20 * time.Millisecond}
	if err := runFleetWithClient(context.Background(), cl, acc, opts, []string{"G4", "G4", "A100"}, 0, strings.NewReader(""), &logBuf); err != nil {
		t.Fatalf("runFleetWithClient failed: %v\nlogs:\n%s", err, logBuf.String())
	}
	if st.created.Load() != 3 || st.deleted.Load() != 3 || len(st.ranksSeen) != 3 {
		t.Fatalf("created=%d deleted=%d ranks=%v", st.created.Load(), st.deleted.Load(), st.ranksSeen)
	}
	if len(colab.ReadLeases(colab.DefaultJournalPath())) != 0 {
		t.Fatalf("expected clean journal after teardown, got %+v", colab.ReadLeases(colab.DefaultJournalPath()))
	}
	verifyFleetTUIRender(t)
}

type fleetMockState struct {
	srv              *httptest.Server
	created, deleted atomic.Int32
	a100BusyOnce     atomic.Bool
	mu               sync.Mutex
	ranksSeen        map[string]bool
}

func startFleetMock(t *testing.T) *fleetMockState {
	t.Helper()
	ms := &fleetMockState{ranksSeen: map[string]bool{}}
	ms.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1beta/runtimes"):
			var req struct {
				RuntimeSpec colab.RuntimeSpecKey `json:"runtimeSpec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.RuntimeSpec.Accelerator == "A100" && !ms.a100BusyOnce.Swap(true) {
				http.Error(w, "RESOURCE_EXHAUSTED: A100 busy", http.StatusTooManyRequests)
				return
			}
			n := ms.created.Add(1)
			_ = json.NewEncoder(w).Encode(colab.Runtime{
				Name: fmt.Sprintf("projects/p/runtimes/r%d", n), RuntimeSpec: req.RuntimeSpec,
				ConnectionInfo: colab.ConnectionInfo{URL: ms.srv.URL, Token: "rt-tok"},
			})
		case r.Method == http.MethodDelete:
			ms.deleted.Add(1)
			w.WriteHeader(http.StatusOK)
		case strings.Contains(r.URL.Path, "/proxy/8123/health"):
			_, _ = io.WriteString(w, `{"ok":true,"uv":true,"cwd":"/content/work"}`)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/proxy/8123/exec"):
			var body colab.ExecRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			ms.mu.Lock()
			ms.ranksSeen[body.Env["COLABGPU_RANK"]] = true
			ms.mu.Unlock()
			if body.Env["COLABGPU_WORLD_SIZE"] != "3" {
				http.Error(w, "bad world size", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = fmt.Fprintf(w, "{\"stream\":\"stdout\",\"data\":\"worker %s rank %s ok\\n\"}\n", body.Env["COLABGPU_WORKER"], body.Env["COLABGPU_RANK"])
			_, _ = io.WriteString(w, "{\"gpu\":{\"name\":\"NVIDIA\",\"vram_used_mb\":24576,\"vram_total_mb\":98304,\"util\":88}}\n{\"exit\":0}\n")
		default:
			_, _ = io.WriteString(w, ")]}'\n{\"currentBalance\":118.5,\"consumptionRateHourly\":15.0}")
		}
	}))
	return ms
}

func verifyFleetTUIRender(t *testing.T) {
	t.Helper()
	fv := tui.FleetView{
		Cmd: "uv run train.py", StartedAt: time.Now().Add(-15 * time.Second), StartCU: 120, LiveCU: 118.5, BurnRate: 15.0,
		Workers: []tui.FleetWorker{
			{ID: "w1", GPU: "G4", State: "running", VRAMUsedMB: 49152, VRAMTotalMB: 98304, Util: 94, Logs: []string{"step 10 loss=0.41"}},
			{ID: "w2", GPU: "G4", State: "done", Duration: 12 * time.Second, PulledFiles: 2},
			{ID: "w3", GPU: "A100", State: "waiting", Round: 1, NextRetryAt: time.Now().Add(8 * time.Second)},
		},
	}
	var frame, summary bytes.Buffer
	tui.RenderFleet(&frame, fv)
	tui.RenderFleetSummary(&summary, fv)
	out := frame.String()
	if !strings.Contains(out, "\x1b[?2026h") || !strings.Contains(out, "\x1b[?2026l") || strings.Contains(out, "\x1b[2J") {
		t.Fatalf("missing sync frame or illegal clear in RenderFleet:\n%q", out)
	}
	if strings.Contains(out, "G4") || !strings.Contains(out, "RTX PRO 6000") || !strings.Contains(out, "Fleet (3 GPUs)") {
		t.Fatalf("bad chip labels or header in RenderFleet:\n%s", out)
	}
	if !strings.Contains(summary.String(), "Fleet complete") || !strings.Contains(summary.String(), "step 10 loss=0.41") {
		t.Fatalf("missing summary card or final log line:\n%s", summary.String())
	}
}
