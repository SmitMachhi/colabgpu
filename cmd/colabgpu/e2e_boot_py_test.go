package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
)

func findTestPython(t *testing.T) string {
	t.Helper()
	candidates := []string{"python3", "python"}
	if out, err := exec.Command("uv", "python", "find").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			candidates = append(candidates, p)
		}
	}
	for _, c := range candidates {
		if err := exec.Command(c, "-c", "import sys").Run(); err == nil {
			return c
		}
	}
	t.Fatal("python interpreter required for boot_*.py E2E tests")
	return ""
}

func TestE2EBootFetchResumeAndSHA256(t *testing.T) {
	py := findTestPython(t)
	payload := bytes.Repeat([]byte("COLABGPU-RANGE-RESUME-0123456789"), 2048) // 64 KiB
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	var sawRange atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=") {
			sawRange.Store(true)
			http.ServeContent(w, r, "weights.bin", time.Time{}, bytes.NewReader(payload))
			return
		}
		http.ServeContent(w, r, "weights.bin", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	work := t.TempDir()
	fetchSrc, err := os.ReadFile(filepath.Join("..", "..", "internal", "colab", "boot_fetch.py"))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(work, "run_fetch.py")
	dest := filepath.Join(work, "weights.bin")
	// Pre-seed 50% partial file to force byte-range HTTP resume.
	if err := os.WriteFile(dest+".part", payload[:len(payload)/2], 0644); err != nil {
		t.Fatal(err)
	}

	pySrc := strings.Join([]string{
		string(fetchSrc),
		fmt.Sprintf("download_file(%q, %q, %d, sha256=%q)", srv.URL+"/weights.bin", dest, len(payload), wantSHA),
	}, "\n")
	if err := os.WriteFile(script, []byte(pySrc), 0644); err != nil {
		t.Fatal(err)
	}
	pyEnv := append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	cmd := exec.Command(py, script)
	cmd.Env = pyEnv
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("resume fetch failed: %v\n%s", err, out)
	}
	if !sawRange.Load() {
		t.Fatal("expected HTTP Range header when resuming .part download")
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("resumed file mismatch (err=%v len=%d want=%d)", err, len(got), len(payload))
	}

	// Negative case: wrong SHA-256 must fail non-zero and leave no valid dest.
	badDest := filepath.Join(work, "bad.bin")
	badScript := filepath.Join(work, "run_bad.py")
	badSrc := strings.Join([]string{
		string(fetchSrc),
		fmt.Sprintf("download_file(%q, %q, %d, sha256=%q)", srv.URL+"/weights.bin", badDest, len(payload), strings.Repeat("0", 64)),
	}, "\n")
	_ = os.WriteFile(badScript, []byte(badSrc), 0644)
	badCmd := exec.Command(py, badScript)
	badCmd.Env = pyEnv
	badOut, badErr := badCmd.CombinedOutput()
	if badErr == nil || !strings.Contains(string(badOut), "sha256 mismatch") {
		t.Fatalf("corrupt sha256 should fail with sha256 mismatch, got err=%v out=%q", badErr, string(badOut))
	}
}

func TestE2ELaunchPlanMatrixAndCommand(t *testing.T) {
	gpus := []string{"G4", "H100", "A100", "L4", "T4"}
	ctxs := []int{0, 4096, 8192, 131072, 524288, 1048576}
	formats := []struct {
		file       string
		wantEngine colab.EngineKind
		wantOK     bool
	}{
		{"model.gguf", colab.EngineLlama, true},
		{"qwen4_35b_a3b.ninfer", colab.EngineNinfer, true},
		{"weights.safetensors", "", false},
	}

	for _, f := range formats {
		for _, gpu := range gpus {
			for _, ctx := range ctxs {
				p, err := colab.NewLaunchPlan(colab.Artifact{
					Repo:  "org/model",
					Files: []string{f.file},
					Bytes: 12_000_000_000,
				}, gpu, ctx)
				validCtx := ctx == 0 || (ctx >= 8192 && ctx <= 524288)
				validGPU := f.wantEngine != colab.EngineNinfer || gpu == "G4"
				wantPass := f.wantOK && validCtx && validGPU
				if wantPass && err != nil {
					t.Fatalf("expected valid (%s, %s, %d), got err: %v", f.file, gpu, ctx, err)
				}
				if !wantPass && err == nil {
					t.Fatalf("expected error for invalid (%s, %s, %d), got plan %+v", f.file, gpu, ctx, p)
				}
				if wantPass && p.Engine == colab.EngineLlama {
					if _, cmd, berr := colab.BuildPlanCommand(p, "hf_secret"); berr != nil || !strings.Contains(cmd, "HF_TOKEN='hf_secret'") || !strings.Contains(cmd, "base64.b64decode(") {
						t.Fatalf("BuildPlanCommand(%+v) = (%q, %v)", p, cmd, berr)
					}
				}
			}
		}
	}
}

func TestE2EBootLlamaFlagsMMProjAndPiVision(t *testing.T) {
	py := findTestPython(t)
	work := t.TempDir()
	stubDir := filepath.Join(work, "stub")
	_ = os.MkdirAll(stubDir, 0755)
	binName := "llama-server"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	stubSrc := `package main
import ("encoding/json"; "fmt"; "os")
func main() {
	for _, a := range os.Args[1:] {
		if a == "--help" { fmt.Println("  --cache-reuse  reuse KV cache"); return }
	}
	b, _ := json.Marshal(os.Args[1:])
	_ = os.WriteFile(os.Getenv("LLAMA_ARGS_OUT"), b, 0600)
}`
	_ = os.WriteFile(filepath.Join(stubDir, "main.go"), []byte(stubSrc), 0644)
	stubBin := filepath.Join(stubDir, binName)
	if out, err := exec.Command("go", "build", "-o", stubBin, filepath.Join(stubDir, "main.go")).CombinedOutput(); err != nil {
		t.Fatalf("build fake llama-server: %v\n%s", err, out)
	}
	tgz := buildSingleFileTarGz(t, binName, stubBin)

	uid := fmt.Sprintf("%d", time.Now().UnixNano())
	ggufName := "vision-m-" + uid + "-Q4_K_M.gguf"
	mmName := "mmproj-" + uid + "-BF16.gguf"
	ggufBytes := append([]byte("GGUF\x03\x00\x00\x00"), bytes.Repeat([]byte{0}, 64)...)
	mmBytes := append([]byte("GGUF\x03\x00\x00\x00"), bytes.Repeat([]byte{1}, 32)...)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/org/vision-m":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "org/vision-m", "pipeline_tag": "image-text-to-text",
				"siblings": []map[string]any{
					{"rfilename": ggufName, "size": len(ggufBytes)},
					{"rfilename": mmName, "size": len(mmBytes)},
				},
			})
		case "/org/vision-m/resolve/main/" + ggufName:
			_, _ = w.Write(ggufBytes)
		case "/org/vision-m/resolve/main/" + mmName:
			_, _ = w.Write(mmBytes)
		case "/repos/ggml-org/llama.cpp/releases":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"assets": []map[string]any{{"name": "llama-b999-bin-ubuntu-cuda-12.8-x64.tar.gz", "size": len(tgz), "browser_download_url": srvURL + "/dl/llama.tar.gz"}},
			}})
		case "/dl/llama.tar.gz":
			_, _ = w.Write(tgz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	_, art, targetGPU, err := hf.ResolveArtifact(context.Background(), srv.Client(), srv.URL+"/api/models", "org/vision-m", "G4", []string{"G4"}, nil)
	if err != nil || !art.Vision || art.MMProj != mmName || targetGPU != "G4" {
		t.Fatalf("ResolveArtifact = (art=%+v, gpu=%q, err=%v)", art, targetGPU, err)
	}
	plan, err := colab.NewLaunchPlan(colab.Artifact{Repo: art.Repo, Files: art.Files, MMProj: art.MMProj, Bytes: art.Bytes, Vision: art.Vision}, targetGPU, 32768)
	if err != nil || plan.Parallel != 4 || !plan.Vision {
		t.Fatalf("NewLaunchPlan = (%+v, %v)", plan, err)
	}
	plan.HFBaseURL, plan.GHBaseURL = srv.URL, srv.URL
	_, bootCmd, err := colab.BuildPlanCommand(plan, "")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(bootCmd, "b64decode('") + len("b64decode('")
	j := strings.Index(bootCmd[i:], "'") + i
	pyBytes, err := base64.StdEncoding.DecodeString(bootCmd[i:j])
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(work, "boot_run.py")
	if err := os.WriteFile(script, pyBytes, 0644); err != nil {
		t.Fatal(err)
	}
	argsOut := filepath.Join(work, "args.json")
	t.Chdir(work)
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join("/tmp", "colabgpu_models", ggufName))
		_ = os.Remove(filepath.Join("/tmp", "colabgpu_models", mmName))
	})
	cmd := exec.Command(py, script)
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost", "LLAMA_ARGS_OUT="+argsOut)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("boot_llama.py run failed: %v\n%s", err, out)
	}
	rawArgs, err := os.ReadFile(argsOut)
	if err != nil {
		t.Fatalf("read captured llama-server args: %v", err)
	}
	var gotArgs []string
	if err := json.Unmarshal(rawArgs, &gotArgs); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(gotArgs, " ")
	for _, want := range []string{"-np 4", "--mmproj ", mmName, "--cache-reuse 256"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("llama-server args %q missing %q", joined, want)
		}
	}

	piPath := filepath.Join(work, "models.json")
	if _, err := piagent.Configure(piPath, colab.ProxyInfo{
		Model: "org/vision-m", GPU: "G4", BaseURL: "https://127.0.0.1:18100/v1", APIKey: "sk-t", Vision: true, ContextSize: 32768,
	}); err != nil {
		t.Fatal(err)
	}
	piRaw, _ := os.ReadFile(piPath)
	if !strings.Contains(string(piRaw), `"image"`) {
		t.Fatalf("pi models.json missing vision image input:\n%s", string(piRaw))
	}
}

func buildSingleFileTarGz(t *testing.T, archiveName, srcPath string) []byte {
	t.Helper()
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: archiveName, Mode: 0755, Size: int64(len(raw))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(raw); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}
