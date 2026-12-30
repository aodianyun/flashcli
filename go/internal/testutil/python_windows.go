//go:build windows

package testutil

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/pythonprovision"
)

func preparedTestPython(repoRoot string) (string, bool) {
	roots := []string{
		strings.TrimSpace(os.Getenv("FLASHCLI_TEST_ENV")),
		filepath.Join(repoRoot, "dist", "test-env"),
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		candidate := filepath.Join(root, "Scripts", "python.exe")
		if pythonprovision.UsablePython(candidate) {
			return candidate, true
		}
	}
	return "", false
}
