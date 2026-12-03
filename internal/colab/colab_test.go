package colab

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestClientLifecycleAndJournalReap(t *testing.T) {
	deleted := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/subscription":
			_, _ = io.WriteString(w, `{"name":"subscription","tier":"SUBSCRIPTION_TIER_PRO_PLUS"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimespecs":
			_, _ = io.WriteString(w, `{"runtimeSpecs":[{"key":{"variant":"VARIANT_GPU","accelerator":"A100","shape":"SHAPE_HIGHMEM"},"eligible":true},{"key":{"variant":"VARIANT_GPU","accelerator":"A100","shape":"SHAPE_STANDARD"},"eligible":true},{"key":{"variant":"VARIANT_GPU","accelerator":"G4","shape":"SHAPE_STANDARD"},"eligible":true},{"key":{"variant":"VARIANT_TPU","accelerator":"V5E1","shape":"SHAPE_STANDARD"},"eligible":true}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/tun/m/ccu-info":
			_, _ = io.WriteString(w, ")]}'\n"+`{"currentBalance":1050.23,"consumptionRateHourly":0,"assignmentsCount":0}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes":
			_, _ = io.WriteString(w, `{"runtimes":[]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			_, _ = io.WriteString(w, `{"name":"runtimes/rt-1","connectionInfo":{"url":"https://8080-x.prod.colab.dev","token":"t1"}}`)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1beta/runtimes/"):
			deleted[strings.TrimPrefix(r.URL.Path, "/v1beta/")] = true
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "tok", QuotaProject: "proj", HTTP: srv.Client()}
	st, err := c.FetchAccountStatus(context.Background())
	if err != nil || st.Tier != "PRO_PLUS" || st.RawTier != "SUBSCRIPTION_TIER_PRO_PLUS" ||
		!reflect.DeepEqual(st.EligibleGPUs, []string{"A100", "G4"}) ||
		!reflect.DeepEqual(st.EligibleTPUs, []string{"V5E1"}) ||
		len(st.Specs) != 3 || st.CCU == nil || st.CCU.CurrentBalance != 1050.23 {
		t.Fatalf("FetchAccountStatus = (%+v, %v)", st, err)
	}
	rt, err := c.CreateRuntime(context.Background(), "G4", "SHAPE_STANDARD")
	if err != nil || rt.Name != "runtimes/rt-1" {
		t.Fatalf("CreateRuntime = (%+v, %v)", rt, err)
	}

	jpath := filepath.Join(t.TempDir(), "journal.json")
	if err := RecordLease(jpath, Lease{RuntimeName: "runtimes/dead-1", GPU: "T4", Port: 59999}); err != nil {
		t.Fatalf("RecordLease err: %v", err)
	}
	reaped, err := ReapStale(context.Background(), c, jpath)
	if err != nil || len(reaped) != 1 || !deleted["runtimes/dead-1"] || len(ReadLeases(jpath)) != 0 {
		t.Fatalf("ReapStale = (%v, %v), deleted=%v, remaining=%v", reaped, err, deleted, ReadLeases(jpath))
	}
}

func TestStartProxyHealthStopAndBootstrapWS(t *testing.T) {
	var gotTok, wsTok string
	readyHits := 0
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/terminals":
			_, _ = io.WriteString(w, `{"name":"term1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/terminals/websocket/term1":
			wsTok = r.Header.Get("X-Colab-Runtime-Proxy-Token")
			accept := wsAcceptKey(r.Header.Get("Sec-WebSocket-Key"))
			hj := w.(http.Hijacker)
			c, rw, _ := hj.Hijack()
			defer c.Close()
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
			_ = rw.Flush()
			readOneFrame(rw)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			readyHits++
			gotTok = r.Header.Get("X-Colab-Runtime-Proxy-Token")
			_, _ = io.WriteString(w, `{"data":[{"id":"qwen"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	conn := ConnectionInfo{URL: backend.URL, Token: "px-99"}
	_, _, cmd := BuildBootCommand("unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF", "llama", 0)
	if !strings.Contains(cmd, "python3 -u -c") || !strings.Contains(cmd, "32768") || strings.Contains(cmd, "0.0.0.0") {
		t.Fatalf("unexpected boot cmd: %s", cmd)
	}
	if _, err := Bootstrap(context.Background(), conn, cmd, BootConfig{HTTP: backend.Client(), PollInterval: 5 * time.Millisecond}); err != nil {
		t.Fatalf("Bootstrap err: %v", err)
	}
	if wsTok != "px-99" || readyHits == 0 {
		t.Fatalf("wsTok=%q readyHits=%d", wsTok, readyHits)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, err := StartProxy(ctx, nil, Runtime{Name: "runtimes/r1", ConnectionInfo: conn}, ProxyInfo{Model: "qwen3-coder-30b", GPU: "G4"}, 0, time.Minute, time.Minute, cancel)
	if err != nil || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("StartProxy = (%q, %v)", addr, err)
	}
	if resp, err := http.Get("http://" + addr + "/v1/models"); err != nil {
		t.Fatalf("GET /v1/models err: %v", err)
	} else {
		resp.Body.Close()
	}
	if gotTok != "px-99" {
		t.Fatalf("proxy token = %q, want px-99", gotTok)
	}
	if _, err := Transition(StateIdle, StateReady); err == nil {
		t.Fatal("expected illegal state transition error")
	}
}

func readOneFrame(r io.Reader) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return
	}
	n := int(h[1] & 0x7f)
	if n == 126 {
		var ext [2]byte
		_, _ = io.ReadFull(r, ext[:])
		n = int(binary.BigEndian.Uint16(ext[:]))
	}
	buf := make([]byte, 4+n)
	_, _ = io.ReadFull(r, buf)
}
