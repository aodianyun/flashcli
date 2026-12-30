package pythonprovision

import (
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
