//go:build !windows

package testutil

import (
	"os"
	"testing"
)

// AssertExecutable checks the Unix executable permission bits.
func AssertExecutable(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.IsDir() || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("%s is not executable: %v", path, info.Mode())
	}
}
