package device

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultStorePathWindowsUsesLocalAppData(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	want := filepath.Join(local, "flashcli-desktop", "device-id")
	if got := DefaultStorePath(); got != want {
		t.Fatalf("DefaultStorePath = %q, want %q", got, want)
	}
	// If the new state directory does not exist yet but a legacy state
	// directory does (the setup rename has not succeeded), keep using legacy.
	if err := os.MkdirAll(filepath.Join(local, "FlashServer"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyWant := filepath.Join(local, "FlashServer", "device-id")
	if got := DefaultStorePath(); got != legacyWant {
		t.Fatalf("legacy DefaultStorePath = %q, want %q", got, legacyWant)
	}
}
