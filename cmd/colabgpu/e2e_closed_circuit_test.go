package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
	skill "github.com/SmitMachhi/colabgpu/skills/colabgpu"
)

func TestE2EClosedCircuitLiveExecAndStep1(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("APPDATA", cfgDir)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	defer srv.Close()

	rtOther := colab.Runtime{
		Name: "projects/p/runtimes/exec-other", RuntimeSpec: colab.RuntimeSpecKey{Accelerator: "G4", Shape: "SHAPE_HIGHMEM"},
		ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "tok"},
	}
	_ = colab.RecordLease(colab.DefaultJournalPath(), colab.Lease{
		RuntimeName: rtOther.Name, GPU: "G4", Model: "exec:w1", PID: os.Getppid(), CreatedAt: time.Now(),
	})

	cl := &colab.Client{HTTP: srv.Client()}
	running := colab.ProbeRunningRuntimes(context.Background(), cl, []colab.Runtime{rtOther}, nil)
	if len(running) != 1 || running[0].ActiveJob != "exec:w1" {
		t.Fatalf("expected active exec:w1 in ProbeRunningRuntimes, got %+v", running)
	}
	var statusBuf bytes.Buffer
	tui.RenderScreen(&statusBuf, tui.ComputeSummary{TierLabel: "Pro+", Running: running, EligibleGPUs: []string{"G4"}}, nil, "", 0, false)
	if !strings.Contains(statusBuf.String(), "running exec:w1") {
		t.Fatalf("status missing live exec job:\n%s", statusBuf.String())
	}
	for _, c := range tui.BuildStep1Choices(tui.ComputeSummary{Running: running, EligibleGPUs: []string{"G4"}}) {
		if c.Kind == "reuse" && c.RuntimeName == rtOther.Name {
			t.Fatalf("Step 1 must not hijack live exec runtime: %+v", c)
		}
	}
	if _, _, found := findReusableRuntime(context.Background(), cl, []colab.Runtime{rtOther}, "org/m", "rtx6000", ""); found {
		t.Fatal("findReusableRuntime must not hijack live exec PID runtime")
	}

	_ = colab.MarkDetached(colab.DefaultJournalPath(), rtOther.Name)
	runningAfter := colab.ProbeRunningRuntimes(context.Background(), cl, []colab.Runtime{rtOther}, nil)
	if runningAfter[0].ActiveJob != "" {
		t.Fatalf("expected detached runtime to clear ActiveJob, got %+v", runningAfter[0])
	}
	var hasReuse bool
	for _, c := range tui.BuildStep1Choices(tui.ComputeSummary{Running: runningAfter, EligibleGPUs: []string{"G4"}}) {
		if c.Kind == "reuse" && c.RuntimeName == rtOther.Name {
			hasReuse = true
		}
	}
	if !hasReuse {
		t.Fatal("detached --keep exec runtime must appear as reusable in Step 1")
	}
}

func TestE2EFleetCancelWaitingAndNoZeroPulled(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("APPDATA", cfgDir)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "RESOURCE_EXHAUSTED: busy", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "tok", HTTP: srv.Client()}
	acc := colab.AccountStatus{Tier: "PRO_PLUS", EligibleGPUs: []string{"T4"}, Specs: []colab.UnlockedSpec{{Accelerator: "T4", Shapes: []string{"SHAPE_STANDARD"}}}}
	fs := newFleetState("python3", []string{"T4", "T4"}, []string{"", ""}, 0, 0, 0, io.Discard, false)

	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- runFleetWorker(ctx, cl, acc, execJobOpts{cmdStr: "true", wait: true, retryWait: time.Second}, 0, "T4", 2, fs)
	}()
	time.Sleep(40 * time.Millisecond)

	startStop := time.Now()
	fs.stopSelected()
	err := <-doneCh
	cancel()
	if err != nil || fs.snapshot().Workers[0].State != "stopped" || time.Since(startStop) > 2*time.Second {
		t.Fatalf("waiting worker stop = (err=%v, state=%q, elapsed=%s)", err, fs.snapshot().Workers[0].State, time.Since(startStop))
	}

	var frame bytes.Buffer
	fv := tui.FleetView{Cmd: "true", Workers: []tui.FleetWorker{{ID: "w1", GPU: "T4", State: "done", Duration: 5 * time.Second}}}
	tui.RenderFleet(&frame, fv)
	if strings.Contains(frame.String(), "0 pulled") {
		t.Fatalf("RenderFleet must omit pulled count when PullDst is empty:\n%s", frame.String())
	}
}

func TestE2EUnifiedAliasesDoctorCompletionsSkill(t *testing.T) {
	if !warmMatches(colab.ProxyInfo{Model: "org/m", GPU: "G4"}, "org/m", "rtx6000") {
		t.Fatal("warmMatches failed to match G4 runtime with -g rtx6000")
	}
	jPath := filepath.Join(t.TempDir(), "journal.json")
	if c := checkLeaseHealth(jPath, 0); c.Status != "ok" {
		t.Fatalf("empty journal = %+v", c)
	}
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: "r-live", GPU: "G4", PID: os.Getpid()})
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: "r-kept", GPU: "T4", Detached: true})
	if c := checkLeaseHealth(jPath, 0); c.Status != "ok" {
		t.Fatalf("live+kept leases should be ok, got %+v", c)
	}
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: "r-dead", GPU: "L4", PID: 999999})
	if c := checkLeaseHealth(jPath, 0); c.Status != "warn" || !strings.Contains(c.Detail, "1 stale") {
		t.Fatalf("expected stale warning, got %+v", c)
	}

	for _, sh := range []string{"bash", "zsh", "powershell"} {
		var buf bytes.Buffer
		if err := cmdCompletion([]string{sh}, &buf); err != nil {
			t.Fatalf("completion %s failed: %v", sh, err)
		}
		for _, flag := range []string{"-n", "--workers", "--new", "--ctx", "--runtime"} {
			if !strings.Contains(buf.String(), flag) {
				t.Fatalf("completion %s missing %s", sh, flag)
			}
		}
	}
	if !strings.Contains(skill.Content, "2xrtx6000,1xA100") || !strings.Contains(skill.Content, "COLABGPU_RANK") {
		t.Fatal("SKILL.md missing multi-GPU fleet exec instructions")
	}
}
