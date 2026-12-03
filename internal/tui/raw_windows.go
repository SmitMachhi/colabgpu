//go:build windows

// raw_windows.go puts the Windows console into raw VT key-reading mode using stdlib syscall only.
package tui

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	enableEchoInput    = 0x0004
	enableLineInput    = 0x0002
	enableVirtualInput = 0x0200
)

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	getConsoleMode = kernel32.NewProc("GetConsoleMode")
	setConsoleMode = kernel32.NewProc("SetConsoleMode")
)

func enableRawInput(in *os.File) (func(), error) {
	h := syscall.Handle(in.Fd())
	var orig uint32
	r, _, err := getConsoleMode.Call(uintptr(h), uintptr(unsafe.Pointer(&orig)))
	if r == 0 {
		return nil, err
	}
	next := (orig &^ (enableEchoInput | enableLineInput)) | enableVirtualInput
	if r2, _, err2 := setConsoleMode.Call(uintptr(h), uintptr(next)); r2 == 0 {
		return nil, err2
	}
	return func() {
		_, _, _ = setConsoleMode.Call(uintptr(h), uintptr(orig))
	}, nil
}
