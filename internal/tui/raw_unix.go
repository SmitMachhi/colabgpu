//go:build !windows

// raw_unix.go puts POSIX terminals into raw single-key mode using stty with zero external deps.
package tui

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

// EnableANSI is a no-op on POSIX terminals where ANSI escapes are native.
func EnableANSI() {}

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
	setCmd := exec.Command("stty", "-icanon", "-echo", "-isig", "-ixon", "min", "1", "time", "0")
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

func queuedBytes(in *os.File) int {
	if in == nil {
		return 0
	}
	var n int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, in.Fd(), uintptr(fionread), uintptr(unsafe.Pointer(&n))); errno != 0 || n <= 0 {
		return 0
	}
	return int(n)
}

// PollCancelKey returns true non-blockingly when Esc or Ctrl+C is queued on POSIX terminal input.
func PollCancelKey(in *os.File) bool {
	n := queuedBytes(in)
	if n <= 0 {
		return false
	}
	buf := make([]byte, min(n, 16))
	readN, err := in.Read(buf)
	if err != nil || readN <= 0 {
		return false
	}
	for _, b := range buf[:readN] {
		if b == 0x1b || b == 0x03 {
			return true
		}
	}
	return false
}

// HasQueuedInput returns true non-blockingly when any byte is waiting on POSIX terminal input.
func HasQueuedInput(in *os.File) bool { return queuedBytes(in) > 0 }
