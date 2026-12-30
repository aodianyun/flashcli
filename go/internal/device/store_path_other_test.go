//go:build !windows

package device

import (
	"path/filepath"
	"testing"
)

func TestDefaultStorePathUsesFlashCLIHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	want := filepath.Join(home, "flashserver", "device-id")
	if got := DefaultStorePath(); got != want {
		t.Fatalf("DefaultStorePath = %q, want %q", got, want)
	}
}
