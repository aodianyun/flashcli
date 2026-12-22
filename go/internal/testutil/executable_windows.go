//go:build windows

package testutil

import (
	"os"
	"strings"
	"testing"
)

// AssertExecutable checks the Windows executable contract: the extracted tool
// is a regular .exe file (Windows has no Unix executable permission bits).
func AssertExecutable(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.IsDir() || !strings.HasSuffix(strings.ToLower(path), ".exe") {
		t.Fatalf("%s is not a Windows executable: %v", path, info.Mode())
	}
}
