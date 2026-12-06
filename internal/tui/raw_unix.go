//go:build !windows

// raw_unix.go puts POSIX terminals into raw single-key mode using stty with zero external deps.
package tui

import (
	"os"
	"os/exec"
	"strings"
)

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
