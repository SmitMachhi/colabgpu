package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type e2eEnv struct {
	exe    string
	binDir string
	appDir string
}

func setupE2E(t *testing.T) e2eEnv {
	t.Helper()
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	appDir := filepath.Join(tmp, "appdata")
	_ = os.MkdirAll(binDir, 0755)
	_ = os.MkdirAll(appDir, 0755)

	name := "colabllm"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(tmp, name)
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
	return e2eEnv{exe: exe, binDir: binDir, appDir: appDir}
}

func (e e2eEnv) run(stdin string, isolatePath bool, args ...string) (string, error) {
	cmd := exec.Command(e.exe, args...)
	cmd.Stdin = strings.NewReader(stdin)
	pathVal := e.binDir
	if !isolatePath {
		if cur := os.Getenv("PATH"); cur != "" {
			pathVal = cur
		}
	}
	env := []string{
		"PATH=" + pathVal,
		"APPDATA=" + e.appDir,
		"HOME=" + e.appDir,
		"XDG_CONFIG_HOME=" + e.appDir,
		"NO_COLOR=1",
	}
	if sr := os.Getenv("SystemRoot"); sr != "" {
		env = append(env, "SystemRoot="+sr)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestE2ENativeOfflineAndHelp(t *testing.T) {
	e := setupE2E(t)
	out, err := e.run("", false)
	if err != nil || !strings.Contains(out, "COLABLLM v0.1.0") || !strings.Contains(out, "COMMANDS") {
		t.Fatalf("help failed: err=%v\n%s", err, out)
	}

	stOut, err := e.run("", false, "status", "--gpu", "T4,L4,A100,G4", "--cu", "200")
	if err != nil || !strings.Contains(stOut, "[PREVIEW]") || !strings.Contains(stOut, "G4") {
		t.Fatalf("status preview failed: err=%v\n%s", err, stOut)
	}

	clampOut, err := e.run("", false, "status", "--gpu", "RTX4090", "--cu", "-5")
	if err != nil || !strings.Contains(clampOut, "0.0 CU") || !strings.Contains(clampOut, "valid: T4, L4, A100, H100, G4") {
		t.Fatalf("clamp/unknown GPU failed: err=%v\n%s", err, clampOut)
	}

	allOut, err := e.run("", false, "status", "--all")
	if err != nil || !strings.Contains(allOut, "ALL MODELS") {
		t.Fatalf("status --all failed: err=%v\n%s", err, allOut)
	}

	snPw, err := e.run("", false, "snippet", "glm-5.3-flash-2.51bpw", "--tool", "claude", "--shell", "pwsh")
	if err != nil || !strings.Contains(snPw, `$env:ANTHROPIC_BASE_URL="http://127.0.0.1:18100"`) {
		t.Fatalf("snippet pwsh failed: err=%v\n%s", err, snPw)
	}

	snSh, err := e.run("", false, "snippet", "glm-5.3-flash-2.51bpw", "--tool", "claude", "--shell", "sh")
	if err != nil || !strings.Contains(snSh, "export ANTHROPIC_BASE_URL=http://127.0.0.1:18100") {
		t.Fatalf("snippet sh failed: err=%v\n%s", err, snSh)
	}

	dryOut, err := e.run("", false, "run", "qwen3-coder-70b-q4", "--claude", "--dry-run")
	if err != nil || !strings.Contains(dryOut, "[DRY RUN]") || !strings.Contains(dryOut, "POST /v1beta/runtimes") || !strings.Contains(dryOut, "CLAUDE CODE") {
		t.Fatalf("dry-run --claude failed: err=%v\n%s", err, dryOut)
	}

	flagPickOut, err := e.run("1\n", false, "--codex", "--gpu", "T4,L4,A100,G4", "--cu", "200")
	if err != nil || !strings.Contains(flagPickOut, "[DRY RUN]") || !strings.Contains(flagPickOut, "CODEX") {
		t.Fatalf("flag-first --codex failed: err=%v\n%s", err, flagPickOut)
	}

	if _, err := e.run("", false, "run", "qwen3-coder-70b-q4", "--claude", "--codex", "--dry-run"); err == nil {
		t.Fatal("conflicting tool flags should fail")
	}
}

func TestE2ENativeDoctorAndPick(t *testing.T) {
	e := setupE2E(t)
	docOut, err := e.run("", false, "doctor")
	if err != nil || !strings.Contains(docOut, "LOGIN") || !strings.Contains(docOut, "QUOTA PROJ") || !strings.Contains(docOut, "COLAB API") {
		t.Fatalf("doctor failed: err=%v\n%s", err, docOut)
	}

	pickOut, err := e.run("1\n", false, "pick", "--gpu", "T4,L4,A100,G4", "--cu", "200")
	if err != nil || !strings.Contains(pickOut, "01") || !strings.Contains(pickOut, "tok/s") || !strings.Contains(pickOut, "[DRY RUN]") {
		t.Fatalf("pick 1 failed: err=%v\n%s", err, pickOut)
	}

	quitOut, err := e.run("q\n", false, "pick", "--gpu", "T4", "--cu", "100")
	if err != nil || strings.Contains(quitOut, "[DRY RUN]") {
		t.Fatalf("pick q failed: err=%v\n%s", err, quitOut)
	}

	eofOut, err := e.run("", false, "pick", "--gpu", "T4", "--cu", "100")
	if err != nil || strings.Contains(eofOut, "[DRY RUN]") {
		t.Fatalf("pick EOF should quit safely: err=%v\n%s", err, eofOut)
	}
}

func TestE2EUnauthenticatedRequiresRealLogin(t *testing.T) {
	e := setupE2E(t)
	for _, args := range [][]string{{"status"}, {"run", "qwen3-coder-70b-q4"}, {"stop"}} {
		out, err := e.run("", true, args...)
		if err == nil || !strings.Contains(out, "SIGN IN") || !strings.Contains(out, "colabllm login") {
			t.Fatalf("%v unauthenticated expected SIGN IN + exit 1, got err=%v\n%s", args, err, out)
		}
		if strings.Contains(out, "[PREVIEW]") {
			t.Fatalf("%v unauthenticated must NEVER fake [PREVIEW]:\n%s", args, out)
		}
	}

	for _, args := range [][]string{{"login"}, {"pick"}} {
		out, err := e.run("", true, args...)
		if err == nil || !strings.Contains(out, "SIGN IN SETUP") || !strings.Contains(out, "colaboratory.googleapis.com") {
			t.Fatalf("%v without oauth/gcloud expected SIGN IN SETUP + exit 1, got err=%v\n%s", args, err, out)
		}
		if strings.Contains(out, "[PREVIEW]") {
			t.Fatalf("%v without --gpu must NEVER fake [PREVIEW]:\n%s", args, out)
		}
	}
}
