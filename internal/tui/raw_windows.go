//go:build windows

// raw_windows.go enables VT ANSI output and raw key input on Windows consoles using stdlib syscall.
package tui

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	enableProcessedInput    = 0x0001
	enableLineInput         = 0x0002
	enableEchoInput         = 0x0004
	enableVirtualInput      = 0x0200
	enableVirtualTermOutput = 0x0004
)

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	getConsoleMode = kernel32.NewProc("GetConsoleMode")
	setConsoleMode = kernel32.NewProc("SetConsoleMode")
)

func enableRawInput(in *os.File) (func(), error) {
	hin := syscall.Handle(in.Fd())
	var origIn uint32
	if r, _, err := getConsoleMode.Call(uintptr(hin), uintptr(unsafe.Pointer(&origIn))); r == 0 {
		return nil, err
	}
	nextIn := (origIn &^ (enableProcessedInput | enableLineInput | enableEchoInput)) | enableVirtualInput
	if r, _, err := setConsoleMode.Call(uintptr(hin), uintptr(nextIn)); r == 0 {
		return nil, err
	}

	hout := syscall.Handle(os.Stdout.Fd())
	var origOut uint32
	hasOut := false
	if r, _, _ := getConsoleMode.Call(uintptr(hout), uintptr(unsafe.Pointer(&origOut))); r != 0 {
		hasOut = true
		_, _, _ = setConsoleMode.Call(uintptr(hout), uintptr(origOut|enableVirtualTermOutput))
	}

	return func() {
		_, _, _ = setConsoleMode.Call(uintptr(hin), uintptr(origIn))
		if hasOut {
			_, _, _ = setConsoleMode.Call(uintptr(hout), uintptr(origOut))
		}
	}, nil
}
