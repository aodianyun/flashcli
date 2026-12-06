//go:build windows

package runtimecontrol

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWSLExeResolution(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, "System32", "wsl.exe")
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SystemRoot", root)
	if got := wslExe(); got != want {
		t.Fatalf("wslExe() = %q, want %q", got, want)
	}

	// A missing System32/wsl.exe falls back to PATH lookup.
	t.Setenv("SystemRoot", t.TempDir())
	if got := wslExe(); got != "wsl.exe" {
		t.Fatalf("wslExe() = %q, want the PATH fallback", got)
	}
}
