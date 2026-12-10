//go:build windows

package setup

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestPurgeWindowsClientSettingsPreservesRecoveryAndUserData(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	state := WindowsStateDir()
	for _, name := range []string{
		"api-url.txt", "distro.txt", "wsl-install-state.json", "wsl-import-state.json",
		filepath.Join("logs", "setup.log"),
	} {
		path := filepath.Join(state, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	vhdx := filepath.Join(t.TempDir(), "ext4.vhdx")
	if err := os.WriteFile(vhdx, []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	i := &installer{out: io.Discard}
	purgeWindowsClientSettings(i)
	if _, err := os.Stat(filepath.Join(state, "api-url.txt")); !os.IsNotExist(err) {
		t.Fatalf("client API URL remains: %v", err)
	}
	for _, path := range []string{
		filepath.Join(state, "distro.txt"),
		filepath.Join(state, "wsl-install-state.json"),
		filepath.Join(state, "wsl-import-state.json"),
		filepath.Join(state, "logs", "setup.log"), vhdx,
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("preserved file %s: %v", path, err)
		}
	}
}
