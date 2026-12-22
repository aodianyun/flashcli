//go:build windows

package setup

import (
	"syscall"
	"unsafe"
)

func nativeProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	kernel := syscall.NewLazyDLL("kernel32.dll")
	open := kernel.NewProc("OpenProcess")
	getExit := kernel.NewProc("GetExitCodeProcess")
	closeHandle := kernel.NewProc("CloseHandle")
	lastErr := kernel.NewProc("GetLastError")
	h, _, _ := open.Call(0x1000, 0, uintptr(pid))
	if h == 0 {
		if errno, _, _ := lastErr.Call(); errno == 5 {
			return true
		}
		return false
	}
	defer closeHandle.Call(h)
	var code uint32
	ok, _, _ := getExit.Call(h, uintptr(unsafe.Pointer(&code)))
	return ok != 0 && code == 259
}
