package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	skill "github.com/SmitMachhi/colabgpu/skills/colabgpu"
)

func TestE2EWheelBuildUVRunAndAutoSkill(t *testing.T) {
	tmp := t.TempDir()
	binName := "colabgpu"
	if runtime.GOOS == "windows" {
		binName = "colabgpu.exe"
	}
	binPath := filepath.Join(tmp, binName)
	buildCmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w -X main.version=v0.2.0", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	whlDir := filepath.Join(tmp, "dist")
	packCmd := exec.Command("go", "run", "../packwheel",
		"-bin", binPath, "-ver", "v0.2.0",
		"-goos", runtime.GOOS, "-goarch", runtime.GOARCH,
		"-readme", "../../README.md", "-out", whlDir,
	)
	packOut, err := packCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("packwheel failed: %v\n%s", err, packOut)
	}
	whlPath := strings.TrimSpace(string(packOut))
	if !strings.HasSuffix(whlPath, ".whl") {
		t.Fatalf("unexpected packwheel output: %q", whlPath)
	}
	verifyWheelZip(t, whlPath, binName)

	if uvBin, err := exec.LookPath("uv"); err == nil {
		uvCmd := exec.Command(uvBin, "tool", "run", "--from", whlPath, "colabgpu", "--version")
		uvOut, err := uvCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("uv tool run failed: %v\n%s", err, uvOut)
		}
		if !strings.Contains(string(uvOut), "colabgpu v0.2.0") {
			t.Fatalf("unexpected uv version output: %q", string(uvOut))
		}
	}

	homeTmp := t.TempDir()
	t.Setenv("HOME", homeTmp)
	t.Setenv("USERPROFILE", homeTmp)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("COLABGPU_NO_AUTO_SKILL", "")

	synced, err := skill.EnsureInstalled()
	if err != nil || len(synced) != 2 {
		t.Fatalf("first EnsureInstalled got (%v, %v), want 2 paths", synced, err)
	}
	synced2, err := skill.EnsureInstalled()
	if err != nil || len(synced2) != 0 {
		t.Fatalf("second EnsureInstalled got (%v, %v), want 0 idempotent paths", synced2, err)
	}
}

func verifyWheelZip(t *testing.T, whlPath, binName string) {
	t.Helper()
	zr, err := zip.OpenReader(whlPath)
	if err != nil {
		t.Fatalf("open wheel zip: %v", err)
	}
	defer zr.Close()

	entries := map[string][]byte{}
	var hasExec bool
	for _, f := range zr.File {
		if f.Flags&0x8 != 0 {
			t.Fatalf("wheel entry %s sets ZIP data descriptor bit", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[f.Name] = data
		if f.Name == "colabgpu-0.2.0.data/scripts/"+binName && f.Mode()&0o111 != 0 {
			hasExec = true
		}
	}
	if !hasExec {
		t.Fatalf("missing executable script entry for %s", binName)
	}
	meta := string(entries["colabgpu-0.2.0.dist-info/METADATA"])
	if !strings.Contains(meta, "Name: colabgpu") || !strings.Contains(meta, "Version: 0.2.0") {
		t.Fatalf("bad METADATA:\n%s", meta)
	}
	whlMeta := string(entries["colabgpu-0.2.0.dist-info/WHEEL"])
	if !strings.Contains(whlMeta, "Root-Is-Purelib: false") {
		t.Fatalf("bad WHEEL:\n%s", whlMeta)
	}
	verifyWheelRecord(t, entries, string(entries["colabgpu-0.2.0.dist-info/RECORD"]))
}

func verifyWheelRecord(t *testing.T, entries map[string][]byte, rec string) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(rec), "\n") {
		parts := strings.Split(line, ",")
		if len(parts) != 3 || parts[1] == "" {
			continue
		}
		data, ok := entries[parts[0]]
		if !ok {
			t.Fatalf("RECORD references missing entry %s", parts[0])
		}
		sum := sha256.Sum256(data)
		wantHash := "sha256=" + base64.RawURLEncoding.EncodeToString(sum[:])
		if parts[1] != wantHash {
			t.Fatalf("hash mismatch for %s: got %s want %s", parts[0], parts[1], wantHash)
		}
	}
}
