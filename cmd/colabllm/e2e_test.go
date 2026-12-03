package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeColabSrc = `package main
import (
	"fmt"
	"os"
	"strings"
)
func main() {
	logPath := os.Getenv("FAKE_LOG")
	if logPath != "" {
		f, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		fmt.Fprintf(f, "colab %s\n", strings.Join(os.Args[1:], " "))
		_ = f.Close()
	}
	if len(os.Args) < 2 { return }
	switch os.Args[1] {
	case "login":
		fmt.Println("Logged in.")
	case "usage":
		if os.Getenv("FAKE_UNAUTH") == "1" {
			fmt.Println("Error: not authenticated. Run colab login")
			os.Exit(1)
		}
		fmt.Printf("Tier: Colab Pro\nCompute Units: %s remaining\n", envOr("FAKE_CU", "200.0"))
	case "new":
		deny := os.Getenv("FAKE_DENY_GPU")
		for i, a := range os.Args {
			if a == "--gpu" && i+1 < len(os.Args) && strings.Contains(deny, os.Args[i+1]) {
				fmt.Fprintf(os.Stderr, "Allocation refused for %s\n", os.Args[i+1])
				os.Exit(1)
			}
		}
		fmt.Println("Session started.")
	case "ssh", "stop":
		fmt.Println("ok")
	}
}
func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" { return v }
	return d
}`

const fakeSSHSrc = `package main
import (
	"fmt"
	"os"
	"strings"
)
func main() {
	logPath := os.Getenv("FAKE_LOG")
	if logPath != "" {
		f, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		fmt.Fprintf(f, "ssh %s\n", strings.Join(os.Args[1:], " "))
		_ = f.Close()
	}
}`

type e2eEnv struct {
	t      *testing.T
	exe    string
	binDir string
	appDir string
	log    string
}

func setupE2E(t *testing.T, withFakes bool) e2eEnv {
	t.Helper()
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	appDir := filepath.Join(tmp, "appdata")
	_ = os.MkdirAll(binDir, 0755)
	_ = os.MkdirAll(appDir, 0755)

	exe := filepath.Join(tmp, "colabllm.exe")
	buildBin(t, ".", exe)
	if withFakes {
		buildInlineGo(t, tmp, "fakecolab.go", fakeColabSrc, filepath.Join(binDir, "colab.exe"))
		buildInlineGo(t, tmp, "fakessh.go", fakeSSHSrc, filepath.Join(binDir, "ssh.exe"))
	}
	return e2eEnv{t: t, exe: exe, binDir: binDir, appDir: appDir, log: filepath.Join(tmp, "calls.log")}
}

func buildBin(t *testing.T, pkg, out string) {
	t.Helper()
	if outRaw, err := exec.Command("go", "build", "-o", out, pkg).CombinedOutput(); err != nil {
		t.Fatalf("go build %s failed: %v\n%s", pkg, err, outRaw)
	}
}

func buildInlineGo(t *testing.T, dir, name, src, out string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	buildBin(t, p, out)
}

func (e e2eEnv) run(stdin string, extraEnv map[string]string, args ...string) (string, error) {
	cmd := exec.Command(e.exe, args...)
	cmd.Stdin = strings.NewReader(stdin)
	pathVal := e.binDir
	if cur := os.Getenv("PATH"); cur != "" && extraEnv["ISOLATE_PATH"] != "1" {
		pathVal = e.binDir + string(os.PathListSeparator) + cur
	}
	env := []string{
		"PATH=" + pathVal,
		"APPDATA=" + e.appDir,
		"HOME=" + e.appDir,
		"XDG_CONFIG_HOME=" + e.appDir,
		"NO_COLOR=1",
		"FAKE_LOG=" + e.log,
		"SystemRoot=" + os.Getenv("SystemRoot"),
	}
	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (e e2eEnv) readLog() string {
	b, _ := os.ReadFile(e.log)
	return string(b)
}

func TestE2EHelpAndOfflinePreview(t *testing.T) {
	e := setupE2E(t, true)
	out, err := e.run("", nil)
	if err != nil || !strings.Contains(out, "COLABLLM v0.1.0") || !strings.Contains(out, "COMMANDS") {
		t.Fatalf("help failed: err=%v\n%s", err, out)
	}
	stOut, err := e.run("", nil, "status", "--gpu", "T4,L4,A100,G4", "--cu", "200")
	if err != nil || !strings.Contains(stOut, "[PREVIEW]") || !strings.Contains(stOut, "G4") {
		t.Fatalf("status preview failed: err=%v\n%s", err, stOut)
	}
	clampOut, err := e.run("", nil, "status", "--gpu", "RTX4090", "--cu", "-5")
	if err != nil || !strings.Contains(clampOut, "0.0 CU") || !strings.Contains(clampOut, "valid: T4, L4, A100, H100, G4") {
		t.Fatalf("clamp/unknown GPU failed: err=%v\n%s", err, clampOut)
	}
	allOut, err := e.run("", nil, "status", "--all")
	if err != nil || !strings.Contains(allOut, "ALL MODELS") {
		t.Fatalf("status --all failed: err=%v\n%s", err, allOut)
	}
	snSh, err := e.run("", nil, "snippet", "glm-5.3-flash-2.51bpw", "--tool", "claude", "--shell", "sh")
	if err != nil || !strings.Contains(snSh, "export ANTHROPIC_BASE_URL=http://127.0.0.1:18100") {
		t.Fatalf("snippet sh failed: err=%v\n%s", err, snSh)
	}
	dryOut, err := e.run("", nil, "run", "qwen3-coder-70b-q4", "--dry-run")
	if err != nil || !strings.Contains(dryOut, "[DRY RUN]") {
		t.Fatalf("dry-run failed: err=%v\n%s", err, dryOut)
	}
	if log := e.readLog(); log != "" {
		t.Fatalf("offline preview/dry-run should make 0 calls to colab, got:\n%s", log)
	}
}

func TestE2EMissingAndUnauthColabCLI(t *testing.T) {
	noColab := setupE2E(t, false)
	for _, args := range [][]string{{"login"}, {"status"}, {"stop"}} {
		out, err := noColab.run("", map[string]string{"ISOLATE_PATH": "1"}, args...)
		if err == nil || !strings.Contains(out, "INSTALL COLAB CLI") || !strings.Contains(out, "Windows note:") {
			t.Fatalf("%v without colab expected INSTALL COLAB CLI + exit 1, got err=%v\n%s", args, err, out)
		}
	}
	pickOut, err := noColab.run("1\n", map[string]string{"ISOLATE_PATH": "1"}, "pick")
	if err != nil || !strings.Contains(pickOut, "[PREVIEW]") || !strings.Contains(pickOut, "Preview mode") || !strings.Contains(pickOut, "[DRY RUN]") {
		t.Fatalf("zero-flag pick without colab expected instant preview, got err=%v\n%s", err, pickOut)
	}

	unauth := setupE2E(t, true)
	out, err := unauth.run("", map[string]string{"FAKE_UNAUTH": "1"}, "status")
	if err == nil || !strings.Contains(out, "SIGN IN") || !strings.Contains(out, "colabllm login") {
		t.Fatalf("unauth status expected SIGN IN prompt, got err=%v\n%s", err, out)
	}
}

func TestE2ELiveStatusProbeAndCache(t *testing.T) {
	e := setupE2E(t, true)
	env := map[string]string{"FAKE_CU": "200.0", "FAKE_DENY_GPU": "G4,H100"}

	out1, err := e.run("", env, "status")
	if err != nil || !strings.Contains(out1, "[LIVE]") || !strings.Contains(out1, "A100") {
		t.Fatalf("first live status failed: err=%v\n%s", err, out1)
	}
	log1 := e.readLog()
	if strings.Count(log1, "colab new") != 5 || strings.Count(log1, "colab stop") != 3 {
		t.Fatalf("expected 5 probes and 3 stops (A100,L4,T4), got:\n%s", log1)
	}
	cacheFile := filepath.Join(e.appDir, "colabllm", "gpus-cache.json")
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("expected %s to exist: %v", cacheFile, err)
	}

	_ = os.Remove(e.log)
	out2, err := e.run("", env, "status")
	if err != nil || !strings.Contains(out2, "A100") {
		t.Fatalf("cached status failed: err=%v\n%s", err, out2)
	}
	if log2 := e.readLog(); strings.Contains(log2, "colab new") {
		t.Fatalf("cached status should NOT re-probe, got:\n%s", log2)
	}

	_ = os.Remove(e.log)
	if _, err := e.run("", env, "status", "--refresh"); err != nil {
		t.Fatalf("refresh status failed: %v", err)
	}
	if log3 := e.readLog(); strings.Count(log3, "colab new") != 5 {
		t.Fatalf("status --refresh should re-probe 5 GPUs, got:\n%s", log3)
	}
}

func TestE2EDoctorAndPick(t *testing.T) {
	e := setupE2E(t, true)
	docOut, err := e.run("", map[string]string{"FAKE_CU": "200.0"}, "doctor")
	if err != nil || !strings.Contains(docOut, "COLAB CLI") || !strings.Contains(docOut, "200.0 CU remaining") {
		t.Fatalf("doctor failed: err=%v\n%s", err, docOut)
	}

	pickOut, err := e.run("1\n", nil, "pick", "--gpu", "T4,L4,A100,G4", "--cu", "200")
	if err != nil || !strings.Contains(pickOut, "01") || !strings.Contains(pickOut, "tok/s") || !strings.Contains(pickOut, "[DRY RUN]") {
		t.Fatalf("pick 1 failed: err=%v\n%s", err, pickOut)
	}

	quitOut, err := e.run("q\n", nil, "pick", "--gpu", "T4", "--cu", "100")
	if err != nil || strings.Contains(quitOut, "[DRY RUN]") {
		t.Fatalf("pick q failed: err=%v\n%s", err, quitOut)
	}
}

func TestE2ERunPaidGuardrailFallbackAndTeardown(t *testing.T) {
	e := setupE2E(t, true)
	freeOut, err := e.run("", map[string]string{"FAKE_CU": "0.0"}, "run", "qwen3-coder-70b-q4")
	if err == nil || !strings.Contains(freeOut, "paid Colab Compute Units required") {
		t.Fatalf("0 CU should block remote run, got err=%v\n%s", err, freeOut)
	}
	if strings.Contains(e.readLog(), "colab new") {
		t.Fatalf("0 CU should never call colab new:\n%s", e.readLog())
	}

	_ = os.Remove(e.log)
	cachePath := filepath.Join(e.appDir, "colabllm", "gpus-cache.json")
	_ = os.MkdirAll(filepath.Dir(cachePath), 0700)
	_ = os.WriteFile(cachePath, []byte(`{"tier":"PRO","gpus":["G4","A100"],"checked_at":"2099-01-01T00:00:00Z"}`), 0600)

	runOut, err := e.run("", map[string]string{"FAKE_CU": "200.0", "FAKE_DENY_GPU": "G4"}, "run", "qwen3-coder-70b-q4")
	if err != nil || !strings.Contains(runOut, "GPU: A100") || !strings.Contains(runOut, "ANTHROPIC_BASE_URL") {
		t.Fatalf("live run with fallback failed: err=%v\n%s", err, runOut)
	}
	log := e.readLog()
	for _, want := range []string{
		"colab new -s colabllm --gpu G4",
		"colab new -s colabllm --gpu A100",
		"--host 127.0.0.1 --port 8000",
		"ssh -N -L 127.0.0.1:18100:127.0.0.1:8000",
		"colab stop -s colabllm",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing side effect %q in log:\n%s", want, log)
		}
	}

	_ = os.Remove(e.log)
	stopOut, err := e.run("", nil, "stop", "--session", "colabllm")
	if err != nil || !strings.Contains(stopOut, `Stopped Colab session "colabllm"`) || !strings.Contains(e.readLog(), "colab stop -s colabllm") {
		t.Fatalf("stop failed: err=%v\n%s\nlog:\n%s", err, stopOut, e.readLog())
	}
}
