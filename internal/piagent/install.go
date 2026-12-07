// install.go detects pi agent and runs the official pi.dev installer when missing.
package piagent

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// InstallCommand returns the official one-line pi installer command for the current OS.
func InstallCommand() string {
	if runtime.GOOS == "windows" {
		return `powershell -c "irm https://pi.dev/install.ps1 | iex"`
	}
	return "curl -fsSL https://pi.dev/install.sh | sh"
}

// BuildInstallCmd constructs the exec.Cmd that runs the official pi.dev installer.
func BuildInstallCmd() *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.Command("powershell", "-NoProfile", "-Command", "irm https://pi.dev/install.ps1 | iex")
	}
	return exec.Command("sh", "-c", "curl -fsSL https://pi.dev/install.sh | sh")
}

// InstallPi interactively installs pi using the official pi.dev installer script.
func InstallPi(in io.Reader, out, errOut io.Writer) error {
	fmt.Fprintf(out, "\n  Installing pi agent via %s ...\n\n", InstallCommand())
	cmd := BuildInstallCmd()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
	return cmd.Run()
}

// FindPi returns the pi binary path from PATH or standard per-OS install directories.
func FindPi() (string, error) {
	if p, err := exec.LookPath("pi"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	var cands []string
	if runtime.GOOS == "windows" {
		if la := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); la != "" {
			cands = append(cands, filepath.Join(la, "pi", "pi.exe"))
		}
		if ad := strings.TrimSpace(os.Getenv("APPDATA")); ad != "" {
			cands = append(cands, filepath.Join(ad, "npm", "pi.cmd"))
		}
		cands = append(cands, filepath.Join(home, ".pi", "bin", "pi.exe"))
	} else {
		cands = append(cands, filepath.Join(home, ".local", "bin", "pi"), filepath.Join(home, ".pi", "bin", "pi"))
	}
	for _, p := range cands {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

// HasPi reports whether pi is installed on PATH or in standard user directories.
func HasPi() bool {
	_, err := FindPi()
	return err == nil
}
