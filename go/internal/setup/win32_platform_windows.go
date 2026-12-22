//go:build windows

package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var getSystemDirectoryProc = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")

// trustedSystemExe resolves a Windows system utility under the real system
// directory instead of trusting PATH.
func trustedSystemExe(name string) (string, error) {
	if name == "" || filepath.Base(name) != name || strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("invalid Windows system executable name %q", name)
	}
	buffer := make([]uint16, 32768)
	length, _, callErr := getSystemDirectoryProc.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if length == 0 {
		return "", fmt.Errorf("GetSystemDirectoryW failed: %w", callErr)
	}
	if length >= uintptr(len(buffer)) {
		return "", fmt.Errorf("GetSystemDirectoryW returned an oversized system directory")
	}
	path := filepath.Join(syscall.UTF16ToString(buffer[:length]), name)
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("locate Windows system executable %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("Windows system executable %s is not a regular file", name)
	}
	return path, nil
}

func currentUserQualified() (string, error) {
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return "", fmt.Errorf("get setup process handle: %w", err)
	}
	sidText, err := tokenSID(process)
	if err != nil {
		return "", fmt.Errorf("read setup process token SID: %w", err)
	}
	return qualifiedAccountForSID(sidText)
}

func qualifiedAccountForSID(sidText string) (string, error) {
	sid, err := syscall.StringToSid(sidText)
	if err != nil {
		return "", fmt.Errorf("parse setup process token SID: %w", err)
	}
	account, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return "", fmt.Errorf("resolve setup process token SID to a Windows account: %w", err)
	}
	account, domain = strings.TrimSpace(account), strings.TrimSpace(domain)
	if account == "" {
		return "", errors.New("setup process token SID resolved to an empty account name")
	}
	if domain != "" {
		return domain + `\` + account, nil
	}
	return account, nil
}
