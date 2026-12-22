//go:build !windows

package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceSetsUnixExecutableBit(t *testing.T) {
	target := filepath.Join(t.TempDir(), "flashcli")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Replace(target, []byte("new")); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("replacement is not executable: %v", info.Mode())
	}
}
