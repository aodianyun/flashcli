//go:build linux

package server

import (
	"os"
	"testing"
)

func TestSaveSettingsOverrideIsOwnerOnly(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	code := "FH-SECRET-0001"
	if err := saveSettingsOverride(settingsOverride{LicenseCode: &code}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(settingsOverridePath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings override mode = %v, want 0600", info.Mode().Perm())
	}
}
