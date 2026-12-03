//go:build windows

package runtimecontrol

import (
	"path/filepath"
	"testing"
)

func TestWSLExeIsAbsolute(t *testing.T) {
	got := wslExe()
	if got == "wsl.exe" {
		t.Skip("wsl.exe is not installed")
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("wslExe() = %q, want an absolute path", got)
	}
}
