//go:build !windows

package pythonprovision

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsExecutableUnixFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "python")
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if isExecutable(file) {
		t.Fatal("non-executable file must be rejected on Unix")
	}
	if err := os.Chmod(file, 0o755); err != nil {
		t.Fatal(err)
	}
	if !isExecutable(file) {
		t.Fatal("executable file must be accepted on Unix")
	}
	if isExecutable(filepath.Join(dir, "missing")) {
		t.Fatal("missing file must not be executable")
	}
	if isExecutable(dir) {
		t.Fatal("directory must not be executable")
	}
}
