//go:build windows

package lockfile

import (
	"syscall"
	"unsafe"
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
	errorAccessDenied              = 5
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess        = kernel32.NewProc("OpenProcess")
	procGetExitCodeProcess = kernel32.NewProc("GetExitCodeProcess")
	procCloseHandle        = kernel32.NewProc("CloseHandle")
	procGetLastError       = kernel32.NewProc("GetLastError")
)

// alive reports whether pid is still running. os.FindProcess always succeeds
// on Windows, so the previous implementation kept stale locks forever.
func alive(pid int) bool {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		// Access denied means the process exists but this user (for example a
		// medium-integrity Agent) cannot query an elevated setup. Treat it as
		// alive so a live lock is never reclaimed, matching the Unix EPERM path.
		if errno, _, _ := procGetLastError.Call(); errno == errorAccessDenied {
			return true
		}
		return false
	}
	defer procCloseHandle.Call(h)
	var code uint32
	ok, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	if ok == 0 {
		return false
	}
	return code == stillActive
}
