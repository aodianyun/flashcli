//go:build windows

package testutil

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// MakeDirLink creates a directory link without requiring Developer Mode:
// try a real symlink first, then fall back to an NTFS junction.
func MakeDirLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	}
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("neither symlink nor junction supported for %s -> %s: %v; mklink: %s",
			link, target, err, strings.TrimSpace(string(out)))
	}
}
