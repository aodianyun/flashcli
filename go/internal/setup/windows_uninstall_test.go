package setup

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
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

func TestWSLUninstallDistroAbsent(t *testing.T) {
	tests := []struct {
		name       string
		listOutput string
		listErr    error
		want       bool
	}{
		{name: "distro already absent", listOutput: "Ubuntu-24.04\r\n", want: true},
		{name: "distro still registered", listOutput: "* flashserver_ubuntu\r\nUbuntu-24.04\r\n", want: false},
		{name: "list failed", listErr: errors.New("WSL unavailable"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			i := &installer{
				out:  io.Discard,
				opts: Options{Action: "uninstall", Uninstall: true, Backend: "wsl", Distro: "flashserver_ubuntu"},
				runner: func(_ context.Context, name string, args ...string) ([]byte, error) {
					if !strings.EqualFold(filepath.Base(name), "wsl.exe") || strings.Join(args, " ") != "--list --quiet" {
						t.Fatalf("unexpected command %q %v", name, args)
					}
					return []byte(tt.listOutput), tt.listErr
				},
			}
			if got := wslUninstallDistroAbsent(context.Background(), i, i.opts); got != tt.want {
				t.Fatalf("wslUninstallDistroAbsent() = %v, want %v", got, tt.want)
			}
		})
	}
}
