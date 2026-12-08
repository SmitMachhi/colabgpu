//go:build !windows

package colab

import (
	"errors"
	"syscall"
)

// ProcessAlive reports whether pid currently refers to a running Unix process.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
