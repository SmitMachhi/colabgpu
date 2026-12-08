// tlc.go resolves and runs TLA+/TLC on formal specs and committed broken variants.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	tlaJarURL    = "https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar"
	tlaJarSHA256 = "28db9aefb82351b746c3d87cfab58a9c82ae704ebcc9ee7544b79e68462d6f1b"
)

type tlcCase struct {
	spec       string
	cfg        string
	expectFail bool
}

var tlcCases = []tlcCase{
	{"spec/Lifecycle.tla", "spec/Lifecycle.cfg", false},
	{"spec/Lifecycle.tla", "spec/Lifecycle_nodelete.cfg", true},
	{"spec/Lifecycle.tla", "spec/Lifecycle_localonly.cfg", true},
	{"spec/IdleSleep.tla", "spec/IdleSleep.cfg", false},
	{"spec/IdleSleep.tla", "spec/IdleSleep_race.cfg", true},
	{"spec/IdleSleep.tla", "spec/IdleSleep_healthreset.cfg", true},
}

func runAllTLC() error {
	if _, err := exec.LookPath("java"); err != nil {
		return fmt.Errorf("java runtime required for TLA+ checks: %w", err)
	}
	jar, err := ensureTLAJar()
	if err != nil {
		return err
	}
	tmpRoot, err := os.MkdirTemp("", "colabgpu-tlc-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpRoot)

	errs := make([]error, len(tlcCases))
	var wg sync.WaitGroup
	for i, tc := range tlcCases {
		wg.Add(1)
		go func(idx int, c tlcCase) {
			defer wg.Done()
			errs[idx] = runOneTLC(jar, filepath.Join(tmpRoot, fmt.Sprintf("r%d", idx)), c)
		}(i, tc)
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func runOneTLC(jar, metaDir string, c tlcCase) error {
	if err := os.MkdirAll(metaDir, 0700); err != nil {
		return err
	}
	absJar, err := filepath.Abs(jar)
	if err != nil {
		return err
	}
	for _, src := range []string{c.spec, c.cfg} {
		raw, rerr := os.ReadFile(src)
		if rerr != nil {
			return rerr
		}
		if werr := os.WriteFile(filepath.Join(metaDir, filepath.Base(src)), raw, 0600); werr != nil {
			return werr
		}
	}
	cmd := exec.Command("java", "-XX:+UseParallelGC", "-cp", absJar, "tlc2.TLC",
		"-workers", "1", "-deadlock", "-metadir", metaDir, "-config", filepath.Base(c.cfg), filepath.Base(c.spec))
	cmd.Dir = metaDir
	out, err := cmd.CombinedOutput()
	txt := string(out)
	if !c.expectFail {
		if err != nil {
			return fmt.Errorf("%s expected PASS, failed (%w):\n%s", c.cfg, err, txt)
		}
		return nil
	}
	if err == nil {
		return fmt.Errorf("%s (broken variant) unexpectedly PASSED", c.cfg)
	}
	if !strings.Contains(txt, "is violated") {
		return fmt.Errorf("%s failed without invariant violation (%w):\n%s", c.cfg, err, txt)
	}
	return nil
}

func ensureTLAJar() (string, error) {
	if p := strings.TrimSpace(os.Getenv("TLA2TOOLS_JAR")); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("TLA2TOOLS_JAR=%s: %w", p, err)
		}
		return p, nil
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dest := filepath.Join(cacheDir, "colabgpu", "tla2tools-1.8.0.jar")
	if ok, _ := verifySHA256(dest, tlaJarSHA256); ok {
		return dest, nil
	}
	return downloadTLAJar(dest)
}

func downloadTLAJar(dest string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tlaJarURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return "", fmt.Errorf("download tla2tools.jar: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download tla2tools.jar: HTTP %d", resp.StatusCode)
	}
	tmp := dest + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	_, cpErr := io.Copy(f, io.LimitReader(resp.Body, 64<<20))
	_ = f.Close()
	if cpErr != nil {
		_ = os.Remove(tmp)
		return "", cpErr
	}
	if ok, got := verifySHA256(tmp, tlaJarSHA256); !ok {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("tla2tools.jar sha256 mismatch: got %s, want %s", got, tlaJarSHA256)
	}
	return dest, os.Rename(tmp, dest)
}

func verifySHA256(path, want string) (bool, string) {
	f, err := os.Open(path)
	if err != nil {
		return false, ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, ""
	}
	got := hex.EncodeToString(h.Sum(nil))
	return got == want, got
}
