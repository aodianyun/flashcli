package pythonprovision

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUsablePythonRejectsMissingPath(t *testing.T) {
	if UsablePython("") {
		t.Fatal("empty path must not be usable")
	}
	if UsablePython(filepath.Join(t.TempDir(), "missing-python")) {
		t.Fatal("missing path must not be usable")
	}
}

func TestUsablePythonRejectsExistingNonInterpreter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "python")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if UsablePython(path) {
		t.Fatal("existing executable that is not a working Python 3.9+ interpreter must be rejected")
	}
}
