//go:build windows

package pythonprovision

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsExecutableWindowsFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "python.exe")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !isExecutable(file) {
		t.Fatalf("isExecutable(%s) = false", file)
	}
	if isExecutable(filepath.Join(dir, "missing.exe")) {
		t.Fatal("missing file must not be executable")
	}
	if isExecutable(dir) {
		t.Fatal("directory must not be executable")
	}
}
