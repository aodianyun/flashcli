package device

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadTrimmed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dmi")
	if err := os.WriteFile(path, []byte("  ASUSTeK COMPUTER INC.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readTrimmed(path); got != "ASUSTeK COMPUTER INC." {
		t.Fatalf("readTrimmed = %q", got)
	}
	if got := readTrimmed(filepath.Join(t.TempDir(), "missing")); got != "" {
		t.Fatalf("missing file = %q", got)
	}
}
