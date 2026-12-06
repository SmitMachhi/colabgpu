//go:build !windows

// raw_unix.go puts POSIX terminals into raw single-key mode using stty with zero external deps.
package tui

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// EnableRaw puts a POSIX terminal into raw single-key mode and returns a restore function.
func EnableRaw(in *os.File) (func(), error) { return enableRawInput(in) }

// TerminalSize returns the terminal columns and rows using stty size with an 80x24 fallback.
func TerminalSize(out *os.File) (cols, rows int) {
	cmd := exec.Command("stty", "size")
	if out != nil {
		cmd.Stdin = out
	} else {
		cmd.Stdin = os.Stdin
	}
	raw, err := cmd.Output()
	if err != nil {
		return 80, 24
	}
	var r, c int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(raw)), "%d %d", &r, &c); err != nil || c <= 0 || r <= 0 {
		return 80, 24
	}
	return c, r
}

func enableRawInput(in *os.File) (func(), error) {
	saveCmd := exec.Command("stty", "-g")
	saveCmd.Stdin = in
	rawState, err := saveCmd.Output()
	if err != nil {
		return nil, err
	}
	orig := strings.TrimSpace(string(rawState))
	setCmd := exec.Command("stty", "-icanon", "-echo", "min", "1", "time", "0")
	setCmd.Stdin = in
	if err := setCmd.Run(); err != nil {
		return nil, err
	}
	return func() {
		rst := exec.Command("stty", orig)
		rst.Stdin = in
		_ = rst.Run()
	}, nil
}

// PollCancelKey returns false safely on POSIX without stealing subsequent Step 3 input.
func PollCancelKey(in *os.File) bool { return false }

// HasQueuedInput returns false safely on POSIX without stealing subsequent Step 2 input.
func HasQueuedInput(in *os.File) bool { return false }
