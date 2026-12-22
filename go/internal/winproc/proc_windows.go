//go:build windows

// Package winproc verifies the executable behind a Windows process ID before
// callers terminate a process recorded in a PID file.
package winproc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const processQueryLimitedInformation = 0x1000

var (
	kernel32                      = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullProcessImageName = kernel32.NewProc("QueryFullProcessImageNameW")
)

// ImagePath returns the executable path for a running process.
func ImagePath(pid int) (string, error) {
	if pid <= 0 {
		return "", errors.New("invalid process id")
	}
	handle, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return "", fmt.Errorf("open process %d: %w", pid, err)
	}
	defer syscall.CloseHandle(handle)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	ok, _, callErr := procQueryFullProcessImageName.Call(
		uintptr(handle),
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if ok == 0 {
		if callErr == syscall.Errno(0) {
			callErr = errors.New("QueryFullProcessImageNameW failed")
		}
		return "", fmt.Errorf("query process %d image: %w", pid, callErr)
	}
	return syscall.UTF16ToString(buf[:size]), nil
}

// MatchesExecutable reports whether pid is still the process whose executable
// is expected. Callers must not terminate a process when this returns false.
func MatchesExecutable(pid int, expected string) (bool, error) {
	if strings.TrimSpace(expected) == "" {
		return false, errors.New("expected executable path is empty")
	}
	actual, err := ImagePath(pid)
	if err != nil {
		return false, err
	}
	actual = filepath.Clean(actual)
	expectedAbs, err := filepath.Abs(expected)
	if err != nil {
		return false, err
	}
	expectedAbs = filepath.Clean(expectedAbs)
	if strings.EqualFold(actual, expectedAbs) {
		return true, nil
	}
	// A bare image name can still identify a process when no directory was
	// configured; production callers pass the installed absolute path.
	if !strings.ContainsAny(expected, `\/:`) {
		return strings.EqualFold(filepath.Base(actual), expected), nil
	}
	actualInfo, actualErr := os.Stat(actual)
	expectedInfo, expectedErr := os.Stat(expectedAbs)
	return actualErr == nil && expectedErr == nil && os.SameFile(actualInfo, expectedInfo), nil
}
