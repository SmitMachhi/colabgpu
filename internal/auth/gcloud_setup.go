// gcloud_setup.go locates/installs Google Cloud CLI and auto-configures a Colab quota project.
package auth

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// FindGcloud locates gcloud on PATH or in standard post-install directories.
func FindGcloud() string {
	if p, err := exec.LookPath("gcloud"); err == nil && p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	var cands []string
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("LOCALAPPDATA"), os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), filepath.Join(home, "AppData", "Local")} {
			if root != "" {
				cands = append(cands, filepath.Join(root, "Google", "Cloud SDK", "google-cloud-sdk", "bin", "gcloud.cmd"))
			}
		}
	case "darwin":
		cands = []string{"/opt/homebrew/share/google-cloud-sdk/bin/gcloud", "/usr/local/share/google-cloud-sdk/bin/gcloud", filepath.Join(home, "google-cloud-sdk", "bin", "gcloud")}
	default:
		cands = []string{"/usr/bin/gcloud", "/snap/bin/gcloud", "/usr/local/bin/gcloud", filepath.Join(home, "google-cloud-sdk", "bin", "gcloud")}
	}
	for _, c := range cands {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

// InstallGcloudCommand returns the platform package-manager command to install Google Cloud CLI.
func InstallGcloudCommand() (bin string, args []string, display string) {
	switch runtime.GOOS {
	case "windows":
		if _, err := exec.LookPath("winget"); err == nil {
			return "winget", []string{"install", "-e", "--id", "Google.CloudSDK", "--accept-package-agreements", "--accept-source-agreements"}, "winget install -e --id Google.CloudSDK"
		}
	case "darwin":
		if _, err := exec.LookPath("brew"); err == nil {
			return "brew", []string{"install", "--cask", "google-cloud-sdk"}, "brew install --cask google-cloud-sdk"
		}
	default:
		if _, err := exec.LookPath("snap"); err == nil {
			return "sudo", []string{"snap", "install", "google-cloud-cli", "--classic"}, "sudo snap install google-cloud-cli --classic"
		}
	}
	return "", nil, "https://cloud.google.com/sdk/docs/install"
}

// InstallGcloud installs Google Cloud CLI quietly, streaming stage labels and returning its path.
func InstallGcloud(ctx context.Context, in io.Reader, onStage func(string)) (string, error) {
	bin, args, display := InstallGcloudCommand()
	if bin == "" {
		return "", fmt.Errorf("no supported package manager found; install Google Cloud CLI manually (%s)", display)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = in
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return "", fmt.Errorf("install Google Cloud CLI (%s): %w", display, err)
	}
	waitCh := make(chan error, 1)
	go func() { err := cmd.Wait(); _ = pw.Close(); waitCh <- err }()
	tail := scanInstallerOutput(pr, onStage)
	if err := <-waitCh; err != nil {
		return "", fmt.Errorf("install Google Cloud CLI (%s): %w\n%s", display, err, strings.Join(tail, "\n"))
	}
	p := FindGcloud()
	if p == "" {
		return "", fmt.Errorf("Google Cloud CLI installed, but gcloud was not found (restart terminal and run `colabgpu login`)")
	}
	return p, nil
}

func scanInstallerOutput(r io.Reader, onStage func(string)) []string {
	var tail []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		tail = append(tail, line)
		if len(tail) > 12 {
			tail = tail[len(tail)-12:]
		}
		if onStage == nil {
			continue
		}
		low := strings.ToLower(line)
		switch {
		case strings.Contains(low, "download"):
			onStage("downloading")
		case strings.Contains(low, "verify") || strings.Contains(low, "hash"):
			onStage("verifying")
		case strings.Contains(low, "install") || strings.Contains(low, "extract"):
			onStage("installing")
		case strings.Contains(low, "success"):
			onStage("finishing")
		}
	}
	return tail
}

func ensureColabProject(ctx context.Context, gcloudBin, explicit string, out io.Writer) (string, error) {
	proj := strings.TrimSpace(explicit)
	if proj == "" {
		var err error
		if proj, err = pickOrCreateProject(ctx, gcloudBin, out); err != nil {
			return "", err
		}
	}
	fmt.Fprintf(out, "  Enabling Colab API on %s...\n", proj)
	for _, args := range [][]string{
		{"services", "enable", "colaboratory.googleapis.com", "--project", proj},
		{"auth", "application-default", "set-quota-project", proj},
	} {
		c := exec.CommandContext(ctx, gcloudBin, args...)
		c.Stdout, c.Stderr = out, out
		if err := c.Run(); err != nil {
			return "", fmt.Errorf("gcloud %s: %w", args[0], err)
		}
	}
	return proj, nil
}

func pickOrCreateProject(ctx context.Context, gcloudBin string, out io.Writer) (string, error) {
	if v := runGcloudValue(ctx, gcloudBin, "config", "get-value", "project"); v != "" && v != "(unset)" {
		return v, nil
	}
	if list := runGcloudValue(ctx, gcloudBin, "projects", "list", "--filter=lifecycleState:ACTIVE", "--format=value(projectId)", "--limit=1"); list != "" {
		first := strings.TrimSpace(strings.Split(list, "\n")[0])
		if first != "" {
			return first, nil
		}
	}
	var b [3]byte
	_, _ = rand.Read(b[:])
	proj := "colabgpu-" + hex.EncodeToString(b[:])
	fmt.Fprintf(out, "  Creating GCP project %s...\n", proj)
	c := exec.CommandContext(ctx, gcloudBin, "projects", "create", proj, "--name=colabgpu")
	c.Stdout, c.Stderr = out, out
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("create GCP project %s: %w", proj, err)
	}
	_ = exec.CommandContext(ctx, gcloudBin, "config", "set", "project", proj).Run()
	return proj, nil
}

func runGcloudValue(ctx context.Context, bin string, args ...string) string {
	raw, err := exec.CommandContext(ctx, bin, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
