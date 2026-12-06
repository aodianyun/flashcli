package setup

import (
	"path/filepath"
	"strings"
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

func TestReleaseVersionFor(t *testing.T) {
	cases := []struct {
		name    string
		action  string
		request string
		build   string
		want    string
	}{
		{"install uses the build version", "install", "", "1.0.13.20261202", "1.0.13.20261202"},
		{"install on dev uses latest", "install", "", "dev", "latest"},
		{"upgrade without a target means latest", "upgrade", "", "1.0.13.20261202", "latest"},
		{"agent upgrade without a target means latest", "upgrade-agent", "", "1.0.13.20261202", "latest"},
		{"explicit target wins", "upgrade", "1.0.14", "1.0.13.20261202", "1.0.14"},
		{"explicit latest wins", "install", "latest", "1.0.13.20261202", "latest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := releaseVersionFor(tc.action, tc.request, tc.build); got != tc.want {
				t.Fatalf("releaseVersionFor(%q, %q, %q) = %q, want %q",
					tc.action, tc.request, tc.build, got, tc.want)
			}
		})
	}
}

func TestCheckUpgradeTarget(t *testing.T) {
	old := version.Version
	version.Version = "1.0.13.20261202"
	t.Cleanup(func() { version.Version = old })

	cases := []struct {
		name    string
		opts    Options
		wantErr bool
	}{
		{"install ignores target", Options{Action: "install", ReleaseVersion: "1.0.1"}, false},
		{"upgrade latest", Options{Action: "upgrade"}, false},
		{"upgrade newer", Options{Action: "upgrade", ReleaseVersion: "1.0.14"}, false},
		{"upgrade same", Options{Action: "upgrade", ReleaseVersion: "1.0.13.20261202"}, false},
		{"upgrade older blocked", Options{Action: "upgrade", ReleaseVersion: "1.0.12"}, true},
		{"upgrade older allowed", Options{Action: "upgrade", ReleaseVersion: "1.0.12", AllowDowngrade: true}, false},
		{"below min compatible", Options{Action: "upgrade", ReleaseVersion: "0.9.0", AllowDowngrade: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkUpgradeTarget(tc.opts)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "downgrade") && !strings.Contains(err.Error(), "min_compatible") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
