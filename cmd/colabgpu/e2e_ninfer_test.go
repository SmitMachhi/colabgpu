package main

import (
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
)

func TestE2ENinferBootConfigSHA256AndT4Refusal(t *testing.T) {
	py := findTestPython(t)
	work := t.TempDir()
	stubDir := filepath.Join(work, "stub")
	_ = os.MkdirAll(stubDir, 0755)
	binName := "ninfer-serve"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	stubSrc := `package main
import ("os")
func main() {
	for i := 1; i+1 < len(os.Args); i++ {
		if os.Args[i] == "--config" {
			raw, _ := os.ReadFile(os.Args[i+1])
			_ = os.WriteFile(os.Getenv("NINFER_TOML_OUT"), raw, 0600)
		}
	}
}`
	_ = os.WriteFile(filepath.Join(stubDir, "main.go"), []byte(stubSrc), 0644)
	stubBin := filepath.Join(stubDir, binName)
	if out, err := exec.Command("go", "build", "-o", stubBin, filepath.Join(stubDir, "main.go")).CombinedOutput(); err != nil {
		t.Fatalf("build fake ninfer-serve: %v\n%s", err, out)
	}
	tgz := buildSingleFileTarGz(t, binName, stubBin)
	sum := sha256.Sum256(tgz)
	wantSHA := hex.EncodeToString(sum[:])

	uid := fmt.Sprintf("%d", time.Now().UnixNano())
	ninferName := "qwen4-" + uid + ".ninfer"
	ninferBytes := []byte("NINFERv3DUMMYPAYLOAD")
	manifestJSON := `{"sources":{"dflash2":{"repo_id":"RadixArk/Qwen4-Dflash2"}},"conversion":{"recipe_details":{"vision":"mixed"}},"runtime":{"dflash2_draft_tokens":{"recommended":7}}}`

	var badSHA atomic.Bool
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/neroued/Qwen4-35B-A3B-NInfer":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "neroued/Qwen4-35B-A3B-NInfer",
				"siblings": []map[string]any{
					{"rfilename": "artifact-manifest.json", "size": len(manifestJSON)},
					{"rfilename": ninferName, "size": len(ninferBytes)},
				},
			})
		case "/neroued/Qwen4-35B-A3B-NInfer/raw/main/artifact-manifest.json":
			_, _ = w.Write([]byte(manifestJSON))
		case "/neroued/Qwen4-35B-A3B-NInfer/resolve/main/" + ninferName:
			_, _ = w.Write(ninferBytes)
		case "/repos/SmitMachhi/colabgpu/releases":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"tag_name": "ninfer-v1",
				"assets": []map[string]any{
					{"name": "ninfer-serve-linux-x64-sm120a.tar.gz", "size": len(tgz), "browser_download_url": srvURL + "/dl/ninfer.tar.gz"},
					{"name": "SHA256SUMS.txt", "size": 100, "browser_download_url": srvURL + "/dl/SHA256SUMS.txt"},
				},
			}})
		case "/dl/ninfer.tar.gz":
			_, _ = w.Write(tgz)
		case "/dl/SHA256SUMS.txt":
			shaLine := wantSHA
			if badSHA.Load() {
				shaLine = strings.Repeat("0", 64)
			}
			_, _ = w.Write([]byte(shaLine + "  ninfer-serve-linux-x64-sm120a.tar.gz\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	_, art, _, err := hf.ResolveArtifact(context.Background(), srv.Client(), srv.URL+"/api/models", "neroued/Qwen4-35B-A3B-NInfer", "G4", []string{"G4"}, nil)
	if err != nil || !art.IsNinfer || !art.Vision || art.Spec != "dflash2" || art.DraftToks != 7 {
		t.Fatalf("ResolveArtifact = (art=%+v, err=%v)", art, err)
	}
	colabArt := colab.Artifact{Repo: art.Repo, Files: art.Files, Bytes: art.Bytes, Vision: art.Vision, Spec: art.Spec, DraftToks: art.DraftToks}
	if _, err := colab.NewLaunchPlan(colabArt, "T4", 131072); err == nil || !strings.Contains(err.Error(), "RTX PRO 6000") {
		t.Fatalf("T4 should reject .ninfer explicitly, got err=%v", err)
	}
	plan, err := colab.NewLaunchPlan(colabArt, "G4", 524288)
	if err != nil || plan.Engine != colab.EngineNinfer || plan.Parallel != 12 {
		t.Fatalf("NewLaunchPlan G4 = (%+v, %v)", plan, err)
	}
	plan.HFBaseURL, plan.GHBaseURL = srv.URL, srv.URL
	_, bootCmd, err := colab.BuildPlanCommand(plan, "")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(bootCmd, "b64decode('") + len("b64decode('")
	j := strings.Index(bootCmd[i:], "'") + i
	pyBytes, _ := base64.StdEncoding.DecodeString(bootCmd[i:j])

	// 1. Corrupt SHA-256 fails non-zero before running binary.
	badWork := filepath.Join(work, "bad")
	_ = os.MkdirAll(badWork, 0755)
	badScript := filepath.Join(badWork, "boot_bad.py")
	_ = os.WriteFile(badScript, pyBytes, 0644)
	badSHA.Store(true)
	t.Chdir(badWork)
	cBad := exec.Command(py, badScript)
	cBad.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost", "COLABGPU_MOUNT="+badWork)
	if out, berr := cBad.CombinedOutput(); berr == nil || !strings.Contains(string(out), "sha256 mismatch") {
		t.Fatalf("bad SHA256 must fail with sha256 mismatch, got (%v, %q)", berr, string(out))
	}

	// 2. Clean SHA-256 launches fake ninfer-serve and writes valid Blackwell TOML.
	badSHA.Store(false)
	okWork := filepath.Join(work, "ok")
	_ = os.MkdirAll(okWork, 0755)
	okScript := filepath.Join(okWork, "boot_ok.py")
	_ = os.WriteFile(okScript, pyBytes, 0644)
	tomlOut := filepath.Join(okWork, "captured.toml")
	t.Chdir(okWork)
	t.Cleanup(func() { _ = os.Remove(filepath.Join("/tmp", "colabgpu_models", ninferName)) })
	cOK := exec.Command(py, okScript)
	cOK.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost", "COLABGPU_MOUNT="+okWork, "NINFER_TOML_OUT="+tomlOut)
	if out, oerr := cOK.CombinedOutput(); oerr != nil {
		t.Fatalf("ninfer boot failed: %v\n%s", oerr, out)
	}
	tomlRaw, err := os.ReadFile(tomlOut)
	if err != nil {
		t.Fatalf("read captured ninfer.toml: %v", err)
	}
	tomlTxt := string(tomlRaw)
	for _, want := range []string{`host = "127.0.0.1"`, `max_context = 524288`, `max_concurrency = 12`, `kv_dtype = "nvfp4"`, `vision = true`, `spec = "dflash2"`, `draft_tokens = 7`} {
		if !strings.Contains(tomlTxt, want) {
			t.Fatalf("ninfer.toml missing %q:\n%s", want, tomlTxt)
		}
	}
}
