package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

func (c testCLI) run(stdin string, args ...string) (string, int) {
	cmd := exec.Command(c.exe, args...)
	cmd.Stdin = strings.NewReader(stdin)
	env := []string{
		"APPDATA=" + c.appDir,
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

func TestE2ECLISurfaceAndBatchWarmProxy(t *testing.T) {
	cli := buildCLI(t)

	if out, code := cli.run("", "version"); code != 0 || !strings.Contains(out, "colabllm v0.1.0") {
		t.Fatalf("version = (%d, %q)", code, out)
	}
	if out, code := cli.run("", "ls", "--json"); code != 2 || !strings.Contains(out, "colabllm login") {
		t.Fatalf("unauthed ls should exit 2, got (%d, %q)", code, out)
	}
	if out, code := cli.run("", "ls", "--gpu", "G4,T4", "--json"); code != 0 || !strings.Contains(out, `"code": "G4"`) || !strings.Contains(out, "qwen3-coder-30b") {
		t.Fatalf("preview ls --json = (%d, %q)", code, out)
	}
	if out, code := cli.run("", "up", "qwen3-coder-30b", "-g", "smart", "--dry-run", "--json"); code != 0 || !strings.Contains(out, `"dry_run":true`) {
		t.Fatalf("up dry-run = (%d, %q)", code, out)
	}

	sdir := filepath.Join(cli.appDir, "skills")
	if out, code := cli.run("", "skill", "install", "--dir", sdir); code != 0 || !strings.Contains(out, "SKILL.md") {
		t.Fatalf("skill install = (%d, %q)", code, out)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_colabllm/health":
			_, _ = fmt.Fprintf(w, `{"model":"qwen3-coder-30b","remote_model":"qwen3-coder:30b","gpu":"G4","local_url":"http://%s"}`, r.Host)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	if out, code := cli.run("{\"id\":\"1\",\"prompt\":\"hi\"}\n", "run", "--port", port, "--json"); code != 0 || !strings.Contains(out, `"text":"OK"`) {
		t.Fatalf("batch run on warm mock = (%d, %q)", code, out)
	}
}
