package setup

import (
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/version"
)

func TestNormalizeSetsLockAndMinCompatible(t *testing.T) {
	home := filepath.Join(t.TempDir(), "flashcli-home")
	opts := normalizeOptions(Env{OS: "linux", Arch: "amd64"}, Options{Home: home})
	if want := filepath.Join(home, "runtime.lock"); opts.LockPath != want {
		t.Fatalf("LockPath = %q, want %q", opts.LockPath, want)
	}
	if opts.MinCompatible != version.MinCompatible {
		t.Fatalf("MinCompatible = %q", opts.MinCompatible)
	}
}

func TestNormalizeWindowsLockUsesHostStateDir(t *testing.T) {
	hostHome := filepath.Join(t.TempDir(), "win-home")
	t.Setenv("FLASHCLI_HOME", hostHome)
	// The WSL home must never be used as a Windows path: it would create a
	// drive-root directory and would not match the Agent's lock.
	opts := normalizeOptions(Env{OS: "windows", Arch: "amd64"}, Options{Home: "/root/.flashcli"})
	if want := filepath.Join(hostHome, "runtime.lock"); opts.LockPath != want {
		t.Fatalf("LockPath = %q, want %q", opts.LockPath, want)
	}
}
