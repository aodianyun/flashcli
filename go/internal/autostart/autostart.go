// Package autostart owns the on-disk autostart marker contract shared by the
// installer, the resident Agent, and flashserver's system snapshot.
package autostart

import (
	"os"
	"path/filepath"
	"strings"
)

// LinuxMarkerPath is the systemd/WSL marker read by /api/v1/system.
const LinuxMarkerPath = "/etc/flashserver/autostart"

// NativeMarkerPath returns the per-user native marker path. The installer and
// Agent use home when set; the Agent's stateDir is the fallback.
func NativeMarkerPath(home, stateDir string) string {
	if home = strings.TrimSpace(home); home != "" {
		return filepath.Join(home, "flashserver", "autostart")
	}
	return filepath.Join(stateDir, "autostart")
}

// NativeStartOncePath returns the one-shot Agent start request path.
func NativeStartOncePath(home, stateDir string) string {
	if home = strings.TrimSpace(home); home != "" {
		return filepath.Join(home, "flashserver", "start-once")
	}
	return filepath.Join(stateDir, "start-once")
}

// ReadEnabled reads a marker; a missing marker means disabled, not an error.
func ReadEnabled(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(strings.ToLower(string(data))) == "enabled", nil
}

// WriteEnabled persists the enabled/disabled marker atomically enough for the
// single-writer installer/Agent flows.
func WriteEnabled(path string, enabled bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	value := "disabled\n"
	if enabled {
		value = "enabled\n"
	}
	return os.WriteFile(path, []byte(value), 0o644)
}

// ReadStatus returns the trimmed marker text for /api/v1/system.
func ReadStatus(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// WriteStartOnce requests one Agent-started daemon run without changing the
// user's autostart preference.
func WriteStartOnce(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("1\n"), 0o644)
}
