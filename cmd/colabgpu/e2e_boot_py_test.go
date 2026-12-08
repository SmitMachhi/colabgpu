package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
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
