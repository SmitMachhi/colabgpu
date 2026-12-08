package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

func TestE2EStream17MBThroughLazyProxy(t *testing.T) {
	cli := buildCLI(t)
	firstChunk := make(chan struct{})
	var gotLen atomic.Int64
	var gotSum atomic.Value

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := sha256.New()
		buf, once := make([]byte, 64<<10), false
		var total int64
		for {
			n, err := r.Body.Read(buf)
			if n > 0 {
				total += int64(n)
				_, _ = h.Write(buf[:n])
				if !once && total >= 512<<10 {
					once = true
					close(firstChunk)
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		gotLen.Store(total)
		gotSum.Store(hex.EncodeToString(h.Sum(nil)))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wokeModel atomic.Value
	info, err := colab.StartLazyProxy(ctx, colab.LazyConfig{
		StateDir: cli.stateDir(), Port: 0, DefaultModel: "default/m", Idle: time.Minute,
		Wake: func(_ context.Context, model string) (colab.WakeTarget, error) {
			wokeModel.Store(model)
			return colab.WakeTarget{
				Info: colab.ProxyInfo{Model: model, RemoteModel: model, GPU: "G4", UseSubpathProxy: true},
				Conn: colab.ConnectionInfo{URL: upstream.URL, Token: "t"},
			}, nil
		},
	}, cancel)
	if err != nil {
		t.Fatalf("StartLazyProxy: %v", err)
	}

	prefix := []byte(`{"model":"org/vision-m","image":"` + strings.Repeat("a", 1<<20))
	tail := []byte(strings.Repeat("b", (16<<20)-len(prefix)) + `"}`)
	wantH := sha256.New()
	_, _ = wantH.Write(prefix)
	_, _ = wantH.Write(tail)
	wantSum := hex.EncodeToString(wantH.Sum(nil))
	wantTotal := int64(len(prefix) + len(tail))

	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		_, _ = pw.Write(prefix)
		select {
		case <-firstChunk:
			_, _ = pw.Write(tail)
		case <-time.After(3 * time.Second):
			_ = pw.CloseWithError(context.DeadlineExceeded)
		}
	}()

	req, _ := http.NewRequest(http.MethodPost, info.LocalURL+"/v1/chat/completions", pr)
	req.Header.Set("Authorization", "Bearer "+info.APIKey)
	resp, err := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 10*time.Second).Do(req)
	if err != nil {
		t.Fatalf("17MB streaming POST failed (proxy buffered >1MB?): %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := wokeModel.Load(); got != "org/vision-m" {
		t.Fatalf("woke model = %v, want org/vision-m", got)
	}
	if gotLen.Load() != wantTotal || gotSum.Load() != wantSum {
		t.Fatalf("upstream got len=%d sum=%v, want len=%d sum=%s", gotLen.Load(), gotSum.Load(), wantTotal, wantSum)
	}
}

func TestE2EIdleSleepWaitsForStreamAndIgnoresHealth(t *testing.T) {
	cli := buildCLI(t)
	streamEntered := make(chan struct{})
	releaseStream := make(chan struct{})
	var sleeps atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(streamEntered)
		<-releaseStream
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "stream-done")
	}))
	defer upstream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	info, err := colab.StartLazyProxy(ctx, colab.LazyConfig{
		StateDir: cli.stateDir(), Port: 0, DefaultModel: "org/m",
		Idle: 100 * time.Millisecond, IdleTick: 20 * time.Millisecond,
		Wake: func(_ context.Context, model string) (colab.WakeTarget, error) {
			return colab.WakeTarget{
				Info: colab.ProxyInfo{Model: model, RemoteModel: model, GPU: "G4", UseSubpathProxy: true},
				Conn: colab.ConnectionInfo{URL: upstream.URL, Token: "t"},
			}, nil
		},
		Sleep: func(colab.WakeTarget) { sleeps.Add(1) },
	}, cancel)
	if err != nil {
		t.Fatalf("StartLazyProxy: %v", err)
	}

	hc := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 5*time.Second)
	type res struct {
		code int
		err  error
	}
	done := make(chan res, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, info.LocalURL+"/v1/chat/completions", strings.NewReader(`{"model":"org/m"}`))
		req.Header.Set("Authorization", "Bearer "+info.APIKey)
		r, e := hc.Do(req)
		if e != nil {
			done <- res{0, e}
			return
		}
		_, _ = io.ReadAll(r.Body)
		r.Body.Close()
		done <- res{r.StatusCode, nil}
	}()

	<-streamEntered
	time.Sleep(240 * time.Millisecond)
	if s := sleeps.Load(); s != 0 {
		close(releaseStream)
		t.Fatalf("idle sleep fired mid-stream (sleeps=%d)", s)
	}
	close(releaseStream)
	r := <-done
	if r.err != nil || r.code != http.StatusOK {
		t.Fatalf("stream result = (%d, %v), want (200, nil)", r.code, r.err)
	}

	deadline := time.Now().Add(time.Second)
	for sleeps.Load() == 0 && time.Now().Before(deadline) {
		hreq, _ := http.NewRequest(http.MethodGet, info.LocalURL+"/_colabgpu/health", nil)
		hreq.Header.Set("Authorization", "Bearer "+info.APIKey)
		if hresp, herr := hc.Do(hreq); herr == nil {
			_ = hresp.Body.Close()
		}
		time.Sleep(25 * time.Millisecond)
	}
	if sleeps.Load() == 0 {
		t.Fatal("health polls prevented idle sleep or idle reaper never fired")
	}
}

func TestE2EProxyWarmModelsAndClosedNoWake(t *testing.T) {
	cli := buildCLI(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()

	var wakes, sleeps atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	info, err := colab.StartLazyProxy(ctx, colab.LazyConfig{
		StateDir: cli.stateDir(), Port: 0, DefaultModel: "org/default",
		Idle: 120 * time.Millisecond, IdleTick: 20 * time.Millisecond,
		Wake: func(_ context.Context, model string) (colab.WakeTarget, error) {
			wakes.Add(1)
			return colab.WakeTarget{
				Info: colab.ProxyInfo{Model: model, RemoteModel: model, GPU: "G4", UseSubpathProxy: true},
				Conn: colab.ConnectionInfo{URL: upstream.URL, Token: "t"},
			}, nil
		},
		Sleep: func(colab.WakeTarget) { sleeps.Add(1) },
	}, cancel)
	if err != nil {
		t.Fatal(err)
	}
	hc := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 3*time.Second)

	req, _ := http.NewRequest(http.MethodPost, info.LocalURL+"/v1/chat/completions", strings.NewReader(`{"model":"org/b"}`))
	req.Header.Set("Authorization", "Bearer "+info.APIKey)
	resp, err := hc.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("wake chat err=%v resp=%v", err, resp)
	}
	resp.Body.Close()

	// Warm /v1/models must return org/b locally without keeping idle awake.
	deadline := time.Now().Add(time.Second)
	for sleeps.Load() == 0 && time.Now().Before(deadline) {
		mreq, _ := http.NewRequest(http.MethodGet, info.LocalURL+"/v1/models", nil)
		mreq.Header.Set("Authorization", "Bearer "+info.APIKey)
		if mr, merr := hc.Do(mreq); merr == nil {
			var lst struct {
				Data []struct{ ID string } `json:"data"`
			}
			_ = json.NewDecoder(mr.Body).Decode(&lst)
			mr.Body.Close()
			if sleeps.Load() == 0 && len(lst.Data) > 0 && lst.Data[0].ID != "org/b" {
				t.Fatalf("warm /v1/models returned %q, want org/b", lst.Data[0].ID)
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if sleeps.Load() == 0 {
		t.Fatal("warm /v1/models polling prevented idle sleep")
	}

	// Cancel proxy; late wake must never create a runtime.
	cancel()
	time.Sleep(80 * time.Millisecond)
	wBefore := wakes.Load()
	wreq, _ := http.NewRequest(http.MethodPost, info.LocalURL+"/v1/chat/completions", strings.NewReader(`{"model":"org/c"}`))
	wreq.Header.Set("Authorization", "Bearer "+info.APIKey)
	if wr, werr := hc.Do(wreq); werr == nil {
		wr.Body.Close()
	}
	if wakes.Load() != wBefore {
		t.Fatalf("Wake fired after shutdown: %d -> %d", wBefore, wakes.Load())
	}
}

func TestE2EBootInvalidCtxNeverCreatesRuntime(t *testing.T) {
	cli := buildCLI(t)
	t.Setenv("APPDATA", cli.appDir)
	t.Setenv("HOME", cli.appDir)
	t.Setenv("XDG_CONFIG_HOME", cli.appDir)

	var created atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "userinfo"):
			_, _ = io.WriteString(w, `{"subscriptionTier":"SUBSCRIPTION_TIER_PRO_PLUS","eligibleGpus":["T4"]}`)
		case strings.Contains(r.URL.Path, "runtimespecs"):
			_, _ = io.WriteString(w, `{"runtimeSpecs":[{"key":{"variant":"VARIANT_GPU","accelerator":"T4","shape":"SHAPE_STANDARD"},"eligible":true}]}`)
		case strings.Contains(r.URL.Path, "runtimes") && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{}`)
		case strings.Contains(r.URL.Path, "assignments") && r.Method == http.MethodPost:
			created.Add(1)
			http.Error(w, "should never provision on invalid ctx", 500)
		case strings.Contains(r.URL.Path, "ccu-info"):
			_, _ = io.WriteString(w, `{"currentBalance":100,"eligibleGpus":["T4"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfgDir := cli.stateDir()
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "oauth.json"), []byte(`{"access_token":"tok","quota_project":"p"}`), 0600)
	t.Setenv("COLABGPU_ACCESS_TOKEN", "tok")

	_, code := cli.run("", "org/m", "-g", "T4", "--ctx", "4096", "--serve")
	if code == 0 {
		t.Fatal("expected non-zero exit for ctx=4096")
	}
	if created.Load() != 0 {
		t.Fatalf("CreateRuntime called %d times on invalid ctx=4096, want 0", created.Load())
	}
}
