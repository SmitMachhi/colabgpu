package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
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
