// colab.go delegates login, usage, VM lifecycle, and SSH proxy to Google's official `colab` CLI.
// Honest limits: live commands require `google-colab-cli` installed (macOS, Linux, or Windows WSL).
package colab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

var (
	// ErrCLINotFound is returned when Google's official `colab` CLI is not on PATH (or WSL).
	ErrCLINotFound = errors.New("Google Colab CLI (colab) not installed")
	// ErrNotSignedIn is returned when `colab usage` reports missing credentials.
	ErrNotSignedIn = errors.New("not signed in to Google Colab (run: colabllm login)")
)

// Runner executes `colab <args...>` and returns combined output.
type Runner func(ctx context.Context, args ...string) ([]byte, error)

// Client wraps Google's official `colab` CLI binary (native or bridged via WSL on Windows).
type Client struct {
	Bin    string
	Prefix []string
	Run    Runner
}

// NewClient locates `colab` on PATH (or inside WSL on Windows) and returns a ready Client.
func NewClient() (*Client, error) {
	if bin, err := exec.LookPath("colab"); err == nil {
		return newExecClient(bin, nil), nil
	}
	if runtime.GOOS == "windows" {
		if bin, ok := findWSLColab(); ok {
			return newExecClient(bin, []string{"wsl", "--"}), nil
		}
	}
	return nil, ErrCLINotFound
}

func newExecClient(bin string, prefix []string) *Client {
	return &Client{
		Bin:    bin,
		Prefix: prefix,
		Run: func(ctx context.Context, args ...string) ([]byte, error) {
			all := append(append([]string(nil), prefix...), append([]string{bin}, args...)...)
			return exec.CommandContext(ctx, all[0], all[1:]...).CombinedOutput()
		},
	}
}

func findWSLColab() (string, bool) {
	if _, err := exec.LookPath("wsl"); err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "wsl", "--", "sh", "-lc", "command -v colab").Output()
	if err != nil {
		return "", false
	}
	bin := strings.TrimSpace(string(out))
	return bin, bin != ""
}

// Login launches `colab login` connected to the caller's terminal streams.
func (c *Client) Login(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error {
	all := append(append([]string(nil), c.Prefix...), c.Bin, "login")
	cmd := exec.CommandContext(ctx, all[0], all[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	return cmd.Run()
}

// FetchUsage queries `colab usage` and parses the returned quota and GPU information.
func (c *Client) FetchUsage(ctx context.Context) (AccountStatus, error) {
	out, err := c.run(ctx, "usage")
	raw := string(out)
	if err != nil {
		if looksUnauth(raw + " " + err.Error()) {
			return AccountStatus{}, ErrNotSignedIn
		}
		return AccountStatus{}, fmt.Errorf("colab usage failed: %s", firstLine(raw, err))
	}
	if looksUnauth(raw) {
		return AccountStatus{}, ErrNotSignedIn
	}
	return ParseUsage(raw), nil
}

// NewSession starts a remote Colab runtime with the requested session name and GPU code.
func (c *Client) NewSession(ctx context.Context, name, gpu string) error {
	if out, err := c.run(ctx, "new", "-s", name, "--gpu", gpu); err != nil {
		return fmt.Errorf("colab new failed: %s", firstLine(string(out), err))
	}
	return nil
}

// StopSession terminates the named remote Colab runtime so Compute Units stop burning.
func (c *Client) StopSession(ctx context.Context, name string) error {
	if out, err := c.run(ctx, "stop", "-s", name); err != nil {
		return fmt.Errorf("colab stop failed: %s", firstLine(string(out), err))
	}
	return nil
}

// ExecSSH runs a remote command on an active Colab session via `colab ssh`.
func (c *Client) ExecSSH(ctx context.Context, name, remoteCmd string) ([]byte, error) {
	out, err := c.run(ctx, "ssh", "-s", name, "--", remoteCmd)
	if err != nil {
		return out, fmt.Errorf("colab ssh failed: %s", firstLine(string(out), err))
	}
	return out, nil
}

// TunnelArgs builds loopback-only OpenSSH forwarding arguments routed via `colab ssh --proxy-mode`.
func (c *Client) TunnelArgs(name string, localPort, remotePort int) []string {
	bin := c.Bin
	if bin == "" {
		bin = "colab"
	}
	proxy := fmt.Sprintf("%s ssh --proxy-mode -s %s", bin, name)
	if len(c.Prefix) > 0 {
		proxy = strings.Join(c.Prefix, " ") + " " + proxy
	}
	return []string{
		"-N",
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, remotePort),
		"-o", "ProxyCommand=" + proxy,
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "ExitOnForwardFailure=yes",
		"root@colab",
	}
}

func (c *Client) run(ctx context.Context, args ...string) ([]byte, error) {
	if c == nil || c.Run == nil {
		return nil, ErrCLINotFound
	}
	return c.Run(ctx, args...)
}

func looksUnauth(s string) bool {
	low := strings.ToLower(s)
	for _, kw := range []string{"not authenticated", "not logged in", "colab login", "no credentials", "invalid token", "unauthorized"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func firstLine(s string, err error) string {
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return err.Error()
}
