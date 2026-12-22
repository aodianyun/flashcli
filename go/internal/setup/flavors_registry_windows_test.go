//go:build windows

package setup

import (
	"syscall"
	"testing"
)

// Real registry boundary: the product uninstall keys live under HKLM and must
// be readable with the same API the flavor adapter uses.
func TestWindowsUninstallRegistryReadable(t *testing.T) {
	ok, err := windowsRegistryKeyExists(
		syscall.Handle(syscall.HKEY_LOCAL_MACHINE),
		windowsUninstallRoot,
		syscall.KEY_WOW64_64KEY,
	)
	if err != nil || !ok {
		t.Fatalf("read HKLM uninstall registry root = %v, %v", ok, err)
	}
}
