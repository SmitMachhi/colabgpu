package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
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
	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

func TestE2EExecShellInitCLI(t *testing.T) {
	cli := buildCLI(t)

	out, code := cli.run("", "exec", "-g", "A100", "--sync", ".", "--pull", "./out", "--max-cu", "15", "-e", "FOO=bar", "--dry-run", "--json", "--", "uv", "run", "train_grpo.py", "--lr", "1e-4")
	if code != 0 {
		t.Fatalf("exec dry-run failed (%d): %s", code, out)
	}
	var execPlan struct {
		DryRun  bool    `json:"dry_run"`
		Mode    string  `json:"mode"`
		GPUMode string  `json:"gpu_mode"`
		Cmd     string  `json:"cmd"`
		Sync    string  `json:"sync"`
		Pull    string  `json:"pull"`
		MaxCU   float64 `json:"max_cu"`
	}
	if err := json.Unmarshal([]byte(out), &execPlan); err != nil {
		t.Fatalf("decode exec plan %q: %v", out, err)
	}
	if !execPlan.DryRun || execPlan.Mode != "exec" || execPlan.GPUMode != "A100" || execPlan.Sync != "." || execPlan.Pull != "./out" || execPlan.MaxCU != 15 || execPlan.Cmd != "uv run train_grpo.py --lr 1e-4" {
		t.Fatalf("unexpected exec dry-run plan: %+v", execPlan)
	}
	out, code = cli.run("", "exec", "-g", "auto", "--dry-run", "--json", "--", "python3", "-c", "import torch; print(torch.cuda.get_device_name(0))")
	if code != 0 || !strings.Contains(out, `"cmd":"python3 -c 'import torch; print(torch.cuda.get_device_name(0))'"`) {
		t.Fatalf("exec quoting dry-run failed (%d): %s", code, out)
	}
	if wOut, wCode := cli.run("", "exec", "-g", "A100", "--wait", "--dry-run", "--json", "--", "true"); wCode != 0 || !strings.Contains(wOut, `"wait":true`) {
		t.Fatalf("exec --wait dry-run failed (%d): %s", wCode, wOut)
	}
	if d := diagnoseError(errGPUBusy, []string{"exec", "-g", "T4"}); d.NextCommand != "colabgpu exec -g auto" {
		t.Fatalf("expected E0201 next_command for exec, got %q", d.NextCommand)
	}
	stAuto := colab.AccountStatus{
		EligibleGPUs: []string{"G4", "H100", "A100", "L4", "T4"},
		Specs:        []colab.UnlockedSpec{{Accelerator: "G4", Shapes: []string{"SHAPE_STANDARD"}}, {Accelerator: "H100", Shapes: []string{"SHAPE_STANDARD"}}, {Accelerator: "A100", Shapes: []string{"SHAPE_STANDARD"}}, {Accelerator: "L4", Shapes: []string{"SHAPE_STANDARD"}}, {Accelerator: "T4", Shapes: []string{"SHAPE_STANDARD"}}},
	}
	_, order, err := buildAttempts("auto", stAuto, 1)
	if err != nil || strings.Join(order, ",") != "T4,L4,A100,H100,G4" {
		t.Fatalf("auto exec order = %v (%v), want T4,L4,A100,H100,G4", order, err)
	}
	if isCapacityErr(errors.New("quota exceeded")) {
		t.Fatal("quota exceeded must not be masked as GPU capacity exhaustion")
	}

	out, code = cli.run("", "shell", "-g", "L4", "--port", "6006", "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"mode":"shell"`) || !strings.Contains(out, `"port":6006`) {
		t.Fatalf("shell dry-run failed (%d): %s", code, out)
	}

	tmpDir := t.TempDir()
	for _, tc := range []struct{ kind, name, must string }{
		{"grpo", "train_grpo.py", "GRPOTrainer"},
		{"sft", "train_sft.py", "SFTTrainer"},
		{"eval", "eval_model.py", "eval_results.jsonl"},
	} {
		dst := filepath.Join(tmpDir, tc.name)
		out, code = cli.run("", "init", tc.kind, "--out", dst)
		if code != 0 {
			t.Fatalf("init %s failed (%d): %s", tc.kind, code, out)
		}
		raw, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("read generated %s: %v", dst, err)
		}
		txt := string(raw)
		if !strings.HasPrefix(txt, "# /// script") || !strings.Contains(txt, tc.must) {
			t.Fatalf("unexpected template %s:\n%s", tc.kind, txt)
		}
		if tc.kind != "eval" && !strings.Contains(txt, "signal.SIGINT") {
			t.Fatalf("%s template missing SIGINT handler", tc.kind)
		}
		if tc.kind == "eval" && (!strings.Contains(txt, "COLABGPU_RANK") || !strings.Contains(txt, "COLABGPU_WORLD_SIZE")) {
			t.Fatalf("eval template missing rank sharding env vars:\n%s", txt)
		}
	}
	grpoFile := filepath.Join(tmpDir, "train_grpo.py")
	if out, code = cli.run("", "init", "grpo", "--out", grpoFile); code == 0 || !strings.Contains(out, "already exists") {
		t.Fatalf("expected overwrite block, got (%d): %s", code, out)
	}
	if out, code = cli.run("", "init", "grpo", "--out", grpoFile, "--force"); code != 0 {
		t.Fatalf("expected --force overwrite to pass, got (%d): %s", code, out)
	}

	helpOut, hCode := cli.run("", "help")
	if hCode != 0 || !strings.Contains(helpOut, "colabgpu exec") || !strings.Contains(helpOut, "colabgpu shell") || !strings.Contains(helpOut, "colabgpu init") {
		t.Fatalf("help missing exec/shell/init (%d): %s", hCode, helpOut)
	}
	for _, sh := range []string{"bash", "zsh", "powershell"} {
		compOut, cCode := cli.run("", "completion", sh)
		if cCode != 0 || !strings.Contains(compOut, "exec") || !strings.Contains(compOut, "shell") || !strings.Contains(compOut, "--max-cu") {
			t.Fatalf("completion %s missing exec/shell/--max-cu (%d): %s", sh, cCode, compOut)
		}
	}
}

func TestE2EExecAgentSyncStreamGPUDeltaPullAndKill(t *testing.T) {
	srcDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(srcDir, ".git"), 0755)
	_ = os.MkdirAll(filepath.Join(srcDir, "__pycache__"), 0755)
	_ = os.WriteFile(filepath.Join(srcDir, ".git", "config"), []byte("ignored"), 0644)
	_ = os.WriteFile(filepath.Join(srcDir, "__pycache__", "mod.pyc"), []byte("ignored"), 0644)
	_ = os.WriteFile(filepath.Join(srcDir, "train.py"), []byte("print('ok')\n"), 0644)

	var mu sync.Mutex
	var syncedFiles []string
	var killedID, killedSig string
	var exitCode atomic.Int32
	var sinceSeen string
	var pullEmpty atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/terminals":
			_, _ = io.WriteString(w, `{"name":"1"}`)
		case strings.HasPrefix(r.URL.Path, "/terminals/websocket/"):
			handleMockWS(w, r, &mu, new(string))
		case r.URL.Path == "/proxy/8123/health":
			_, _ = io.WriteString(w, `{"ok":true,"uv":true,"drive":false,"cwd":"/content/work"}`)
		case r.Method == http.MethodPut && r.URL.Path == "/proxy/8123/sync":
			dst := t.TempDir()
			if _, err := colab.UnpackTarGz(r.Body, dst); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = filepath.Walk(dst, func(p string, info os.FileInfo, err error) error {
				if err == nil && !info.IsDir() {
					rel, _ := filepath.Rel(dst, p)
					mu.Lock()
					syncedFiles = append(syncedFiles, filepath.ToSlash(rel))
					mu.Unlock()
				}
				return nil
			})
			_, _ = io.WriteString(w, `{"ok":true}`)
		case r.Method == http.MethodPost && r.URL.Path == "/proxy/8123/exec":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = io.WriteString(w, "{\"stream\":\"stdout\",\"data\":\"step 1\\n\"}\n")
			_, _ = io.WriteString(w, "{\"ping\":1}\n")
			_, _ = io.WriteString(w, "{\"gpu\":{\"name\":\"NVIDIA A100-SXM4-80GB\",\"vram_used_mb\":40960,\"vram_total_mb\":81920,\"util\":97}}\n")
			_, _ = io.WriteString(w, "{\"stream\":\"stderr\",\"data\":\"warn\\n\"}\n")
			_, _ = io.WriteString(w, "{\"exit\":"+map[bool]string{true: "42", false: "0"}[exitCode.Load() == 42]+"}\n")
		case r.Method == http.MethodGet && r.URL.Path == "/proxy/8123/pull":
			mu.Lock()
			sinceSeen = r.URL.Query().Get("since")
			mu.Unlock()
			w.Header().Set("X-Colabgpu-Now", "1700000100.500")
			if pullEmpty.Load() {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "application/gzip")
			if r.URL.Query().Get("path") == "evil" {
				writeRawTarGz(w, "../escape.txt", "boom")
				return
			}
			writeRawTarGz(w, "ckpt/weights.bin", "saved")
		case r.Method == http.MethodPost && r.URL.Path == "/proxy/8123/kill":
			mu.Lock()
			killedID, killedSig = r.URL.Query().Get("id"), r.URL.Query().Get("sig")
			mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rt := colab.Runtime{Name: "projects/p/runtimes/r1", ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "rt-tok"}}
	ag, health, err := colab.EnsureExecAgent(context.Background(), &colab.Client{HTTP: srv.Client()}, rt, 8123, "agent-tok", io.Discard)
	if err != nil || !health.OK || !health.UV {
		t.Fatalf("EnsureExecAgent = (%+v, %v)", health, err)
	}
	n, err := ag.SyncDir(context.Background(), srcDir, "/content/work")
	if err != nil || n != 1 {
		t.Fatalf("SyncDir = (%d, %v)", n, err)
	}
	if len(syncedFiles) != 1 || syncedFiles[0] != "train.py" {
		t.Fatalf("expected only train.py synced, got %v", syncedFiles)
	}

	var stdout, stderr bytes.Buffer
	var gpus []colab.GPUStat
	rc, err := ag.Run(context.Background(), colab.ExecRequest{ID: "job-1", Cmd: "uv run train.py"}, &stdout, &stderr, func(g colab.GPUStat) {
		gpus = append(gpus, g)
	})
	if err != nil || rc != 0 || stdout.String() != "step 1\n" || stderr.String() != "warn\n" || len(gpus) != 1 || gpus[0].Util != 97 {
		t.Fatalf("Run mismatch: rc=%d err=%v out=%q errOut=%q gpus=%+v", rc, err, stdout.String(), stderr.String(), gpus)
	}
	exitCode.Store(42)
	if rc, err = ag.Run(context.Background(), colab.ExecRequest{ID: "job-2", Cmd: "fail"}, io.Discard, io.Discard, nil); err != nil || rc != 42 {
		t.Fatalf("expected non-zero rc=42, got (%d, %v)", rc, err)
	}

	outDir := t.TempDir()
	pn, nextSince, err := ag.PullPath(context.Background(), "./out", outDir, 0)
	if err != nil || pn != 1 || nextSince != 1700000100.5 {
		t.Fatalf("PullPath = (%d, %v, %v)", pn, nextSince, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(outDir, "ckpt", "weights.bin")); string(raw) != "saved" {
		t.Fatalf("pulled file mismatch: %q", string(raw))
	}
	pullEmpty.Store(true)
	pn, _, err = ag.PullPath(context.Background(), "./out", outDir, nextSince)
	if err != nil || pn != 0 || sinceSeen != "1700000100.500" {
		t.Fatalf("delta 204 pull mismatch: n=%d since=%q err=%v", pn, sinceSeen, err)
	}
	pullEmpty.Store(false)
	if _, _, err = ag.PullPath(context.Background(), "evil", outDir, 0); err == nil {
		t.Fatal("expected tar path-traversal rejection")
	}
	if err = ag.Kill(context.Background(), "job-1", "INT"); err != nil || killedID != "job-1" || killedSig != "INT" {
		t.Fatalf("Kill mismatch: (%q, %q, %v)", killedID, killedSig, err)
	}
}

func TestE2EMaxCUBudgetGuard(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		bal := 100.0 - float64(n)*6.0
		_, _ = io.WriteString(w, ")]}'\n"+`{"currentBalance":`+map[bool]string{true: "94.0", false: "88.0"}[bal >= 93]+`,"consumptionRateHourly":12.0}`)
	}))
	defer srv.Close()

	cl := &colab.Client{TunnelURL: srv.URL, Token: "tok", HTTP: srv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	exceeded := make(chan float64, 1)
	go watchMaxCU(ctx, cl, 10.0, 100.0, 15*time.Millisecond, func(spent float64) {
		exceeded <- spent
	})
	select {
	case spent := <-exceeded:
		if spent < 10.0 {
			t.Fatalf("expected spent >= 10, got %.1f", spent)
		}
	case <-ctx.Done():
		t.Fatal("watchMaxCU did not trigger on budget exceed")
	}
}

func TestE2EShellFullDuplexWebSocketPTY(t *testing.T) {
	gotResize := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/terminals" {
			_, _ = io.WriteString(w, `{"name":"pty1"}`)
			return
		}
		hj, _ := w.(http.Hijacker)
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		h := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		// Piggyback initial Jupyter setup frame in the same buffer right after 101 headers.
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(h[:]) + "\r\n\r\n")
		writeServerWSFrame(rw, 0x81, []byte(`["setup",{}]`))
		_ = rw.Flush()

		msg := readMaskedTextFrame(rw.Reader)
		gotResize <- msg
		writeServerWSFrame(rw, 0x89, []byte("hb"))
		_ = rw.Flush()
		var pong, stdinText string
		for pong == "" || stdinText == "" {
			var op byte
			var frame string
			op, frame = readMaskedFrameOp(rw.Reader)
			if op == 0 {
				break
			}
			if op == 0x0A {
				pong = frame
				continue
			}
			var arr []string
			if json.Unmarshal([]byte(frame), &arr) == nil && len(arr) == 2 && arr[0] == "stdin" {
				stdinText = arr[1]
			}
		}
		reply, _ := json.Marshal([]string{"stdout", "echo:" + pong + ":" + stdinText})
		writeServerWSFrame(rw, 0x81, reply)
		writeServerWSFrame(rw, 0x81, []byte(`["disconnect",{}]`))
		_ = rw.Flush()
	}))
	defer srv.Close()

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := colab.RunShell(ctx, srv.Client(), colab.ConnectionInfo{URL: srv.URL, Token: "t"}, strings.NewReader("nvidia-smi\n"), &out, func() (int, int) { return 120, 40 })
	if err != nil {
		t.Fatalf("RunShell failed: %v", err)
	}
	if r := <-gotResize; !strings.Contains(r, `"set_size",40,120`) {
		t.Fatalf("expected resize [set_size,40,120], got %q", r)
	}
	if !strings.Contains(out.String(), "echo:hb:nvidia-smi\n") {
		t.Fatalf("expected pong + echoed PTY output, got %q", out.String())
	}
}

func TestE2EPortForwardArbitraryPortPQC(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proxy/6006/scalars" {
			http.Error(w, "bad path "+r.URL.Path, http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, "tensorboard-ok")
	}))
	defer backend.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := colab.Runtime{Name: "projects/p/runtimes/r1", ConnectionInfo: colab.ConnectionInfo{URL: backend.URL, Token: "rt"}}
	info, err := colab.StartProxy(ctx, nil, rt, colab.ProxyInfo{
		Model: "port:6006", GPU: "A100", RuntimeName: rt.Name, UseSubpathProxy: true, RemotePort: 6006, StartedAt: time.Now(),
	}, t.TempDir(), 0, time.Minute, time.Minute, cancel)
	if err != nil {
		t.Fatalf("StartProxy: %v", err)
	}
	hc := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 3*time.Second)
	resp := doAuthReq(t, hc, http.MethodGet, info.LocalURL+"/scalars", info.APIKey, "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(raw) != "tensorboard-ok" {
		t.Fatalf("unexpected proxied response: %q", string(raw))
	}
}

func writeRawTarGz(w io.Writer, name, content string) {
	gw := gzip.NewWriter(w)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(content))})
	_, _ = io.WriteString(tw, content)
	_ = tw.Close()
	_ = gw.Close()
}

func writeServerWSFrame(w io.Writer, opcode byte, payload []byte) {
	var hdr [4]byte
	hdr[0] = opcode
	n := len(payload)
	if n < 126 {
		hdr[1] = byte(n)
		_, _ = w.Write(hdr[:2])
	} else {
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		_, _ = w.Write(hdr[:4])
	}
	_, _ = w.Write(payload)
}

func readMaskedFrameOp(br *bufio.Reader) (byte, string) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return 0, ""
	}
	n := int(hdr[1] & 0x7f)
	if n == 126 {
		var ext uint16
		_ = binary.Read(br, binary.BigEndian, &ext)
		n = int(ext)
	}
	var mask [4]byte
	_, _ = io.ReadFull(br, mask[:])
	payload := make([]byte, n)
	_, _ = io.ReadFull(br, payload)
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return hdr[0] & 0x0f, string(payload)
}

func TestE2EProvisionWithWaitRetriesUntilAvailable(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes" {
			if calls.Add(1) < 3 {
				http.Error(w, "CreateAssignment: generic::resource_exhausted", http.StatusTooManyRequests)
				return
			}
			_, _ = io.WriteString(w, `{"name":"projects/p/runtimes/r-wait","runtimeSpec":{"variant":"VARIANT_GPU","accelerator":"L4","shape":"SHAPE_STANDARD"}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, Token: "tok", HTTP: srv.Client()}
	st := colab.AccountStatus{
		EligibleGPUs: []string{"L4"},
		Specs:        []colab.UnlockedSpec{{Accelerator: "L4", Shapes: []string{"SHAPE_STANDARD"}}},
	}
	var prog bytes.Buffer
	rt, gpu, _, err := provisionWithWait(context.Background(), cl, "L4", st, 1, true, 10*time.Millisecond, &prog, nil)
	if err != nil || gpu != "L4" || rt.Name != "projects/p/runtimes/r-wait" || calls.Load() != 3 {
		t.Fatalf("provisionWithWait = (%+v, %q, %v, calls=%d)", rt, gpu, err, calls.Load())
	}
	if !strings.Contains(prog.String(), "retrying in") {
		t.Fatalf("expected retrying progress message, got:\n%s", prog.String())
	}

	calls.Store(0)
	cctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()
	if _, _, _, err = provisionWithWait(cctx, cl, "L4", st, 1, true, time.Second, io.Discard, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during retry wait, got %v", err)
	}
}
