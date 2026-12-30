package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/pythonprovision"
)

// RequirePython returns a usable Python 3.9+ interpreter for Go tests that
// execute Python fixtures. It validates explicit overrides, searches PATH/launchers
// via the production resolver (which rejects Windows Store shims), and falls
// back to the prepared repository test environment through the platform
// adapter when present.
func RequirePython(t *testing.T) string {
	t.Helper()
	for _, key := range []string{
		"FLASHCLI_SETUP_PYTHON", "FLASHCLI_PYTHON", "FLASHCLI_TEST_PY312",
		"FLASHCLI_BASE_PYTHON", "FLASHCLI_PY312_BIN",
	} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" && pythonprovision.UsablePython(value) {
			return value
		}
	}
	if path, ok := pythonprovision.FindAnyPython(); ok {
		return path
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		// file is <repo>/go/internal/testutil/python.go.
		repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(file))))
		if path, ok := preparedTestPython(repoRoot); ok {
			return path
		}
	}
	t.Fatal("dev/pr profile requires a usable Python 3.9+ interpreter (set FLASHCLI_PYTHON or prepare dist/test-env)")
	return ""
}
