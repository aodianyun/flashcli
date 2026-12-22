//go:build !windows

package testutil

import (
	"os"
	"testing"
)

// MakeDirLink creates a directory symlink. On Unix a symlink is the native
// link primitive; the shared tests use this as their only directory-link setup.
func MakeDirLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink %s -> %s: %v", link, target, err)
	}
}
