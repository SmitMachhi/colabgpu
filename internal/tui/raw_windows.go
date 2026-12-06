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
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	getConsoleMode         = kernel32.NewProc("GetConsoleMode")
	setConsoleMode         = kernel32.NewProc("SetConsoleMode")
	peekConsoleInput       = kernel32.NewProc("PeekConsoleInputW")
	flushConsoleInputBuf   = kernel32.NewProc("FlushConsoleInputBuffer")
)

type consoleInputRec struct {
	EventType uint16
	_         uint16
	KeyDown   int32
	Repeat    uint16
	VKey      uint16
	ScanCode  uint16
	UChar     uint16
	CtrlState uint32
}

// PollCancelKey returns true non-blockingly when Esc or Ctrl+C is queued on Windows console input.
func PollCancelKey(in *os.File) bool {
	if in == nil {
		return false
	}
	hin := syscall.Handle(in.Fd())
	var recs [16]consoleInputRec
	var n uint32
	if r, _, _ := peekConsoleInput.Call(uintptr(hin), uintptr(unsafe.Pointer(&recs[0])), 16, uintptr(unsafe.Pointer(&n))); r == 0 || n == 0 {
		return false
	}
	for i := uint32(0); i < n; i++ {
		if recs[i].EventType == 1 && recs[i].KeyDown != 0 && (recs[i].VKey == 0x1b || recs[i].UChar == 0x03) {
			_, _, _ = flushConsoleInputBuf.Call(uintptr(hin))
			return true
		}
	}
	return false
}

// HasQueuedInput returns true non-blockingly when any key press is waiting without consuming it.
func HasQueuedInput(in *os.File) bool {
	if in == nil {
		return false
	}
	hin := syscall.Handle(in.Fd())
	var recs [16]consoleInputRec
	var n uint32
	if r, _, _ := peekConsoleInput.Call(uintptr(hin), uintptr(unsafe.Pointer(&recs[0])), 16, uintptr(unsafe.Pointer(&n))); r == 0 || n == 0 {
		return false
	}
	for i := uint32(0); i < n; i++ {
		if recs[i].EventType == 1 && recs[i].KeyDown != 0 {
			return true
		}
	}
	return false
}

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
