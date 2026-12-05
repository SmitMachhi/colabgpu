package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type testCLI struct {
	exe    string
	appDir string
}

func buildCLI(t *testing.T) testCLI {
	t.Helper()
	tmp := t.TempDir()
	name := "colabllm"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(tmp, name)
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
	appDir := filepath.Join(tmp, "app")
	_ = os.MkdirAll(appDir, 0755)
	return testCLI{exe: exe, appDir: appDir}
}

func (c testCLI) stateDir() string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(c.appDir, "Library", "Application Support", "colabllm")
	}
	return filepath.Join(c.appDir, "colabllm")
}

func (c testCLI) run(stdin string, args ...string) (string, int) {
	cmd := exec.Command(c.exe, args...)
	cmd.Stdin = strings.NewReader(stdin)
	env := []string{
		"APPDATA=" + c.appDir,
		"USERPROFILE=" + c.appDir,
		"HOME=" + c.appDir,
		"XDG_CONFIG_HOME=" + c.appDir,
		"PATH=" + os.Getenv("PATH"),
	}
	if sr := os.Getenv("SystemRoot"); sr != "" {
		env = append(env, "SystemRoot="+sr)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return string(out), ee.ExitCode()
	}
	return string(out), 1
}

func TestE2ECLISurfaceAndSafety(t *testing.T) {
	cli := buildCLI(t)

	if out, code := cli.run("", "version"); code != 0 || !strings.Contains(out, "colabllm ") {
		t.Fatalf("version = (%d, %q)", code, out)
	}
	if out, code := cli.run("", "foo"); code != 1 {
		t.Fatalf("unknown cmd should exit 1, got (%d, %q)", code, out)
	}
	for _, dead := range []string{"up", "run", "ls"} {
		if out, code := cli.run("", dead); code != 1 {
			t.Fatalf("legacy verb %q should exit 1, got (%d, %q)", dead, code, out)
		}
	}
	if out, code := cli.run("", "status", "--json"); code != 2 || !strings.Contains(out, "colabllm login") {
		t.Fatalf("unauthed status should exit 2, got (%d, %q)", code, out)
	}
	if out, code := cli.run("", "login"); code != 2 || !strings.Contains(out, "console.cloud.google.com/projectcreate") {
		t.Fatalf("unauthed login should print setup & exit 2, got (%d, %q)", code, out)
	}
	if out, code := cli.run("", "unsloth/Qwen3.8-27B-GGUF"); code != 1 || strings.Contains(out, "Requesting") {
		t.Fatalf("empty prompt must fail before Colab boot, got (%d, %q)", code, out)
	}
	if out, code := cli.run("", "unsloth/Qwen3.8-27B-GGUF", "--json"); code != 1 || strings.Contains(out, "Requesting") {
		t.Fatalf("empty JSONL must fail before Colab boot, got (%d, %q)", code, out)
	}
	if out, code := cli.run("", "unsloth/Qwen3.8-27B-GGUF", "-g", "G4", "--dry-run"); code != 0 || len(out) > 300 || !strings.Contains(out, "X25519MLKEM768") {
		t.Fatalf("human dry-run should be concise PQC summary, got (%d, %q)", code, out)
	}
	if out, code := cli.run("", "unsloth/Qwen3.8-27B-GGUF", "-g", "G4", "--dry-run", "--json"); code != 0 || !strings.Contains(out, `"dry_run":true`) {
		t.Fatalf("json dry-run = (%d, %q)", code, out)
	}
	if out, code := cli.run("", "skill", "install", "--dir", filepath.Join(cli.appDir, "skills")); code != 0 || !strings.Contains(out, "SKILL.md") {
		t.Fatalf("skill install = (%d, %q)", code, out)
	}
	if out, code := cli.run("", "stop"); code != 0 || !strings.Contains(out, "No active") {
		t.Fatalf("clean stop = (%d, %q)", code, out)
	}
}
