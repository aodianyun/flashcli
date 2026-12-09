package server

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

// settingsOverride is the subset of scheduler settings writable through
// PATCH /api/v1/settings. It is stored separately from the daemon config so a
// normal user can change it without root and without rewriting the installed
// unit's config file.
type settingsOverride struct {
	// IdleStopSeconds is nil when no override is stored. A stored 0 disables
	// idle stop (the scheduler treats <= 0 as disabled).
	IdleStopSeconds *int `json:"idle_stop_seconds,omitempty"`
	// MaxLoaded is nil when no override is stored. A stored 0 means no slot
	// limit; a positive value caps resident models without stopping any that
	// are already running.
	MaxLoaded *int `json:"max_loaded,omitempty"`
}

func settingsOverridePath() string {
	return filepath.Join(paths.Home(), "flashserver", "settings.json")
}

func loadSettingsOverride() (settingsOverride, bool) {
	blob, err := os.ReadFile(settingsOverridePath())
	if err != nil {
		return settingsOverride{}, false
	}
	var out settingsOverride
	if json.Unmarshal(blob, &out) != nil {
		return settingsOverride{}, false
	}
	return out, out.IdleStopSeconds != nil || out.MaxLoaded != nil
}

func saveSettingsOverride(out settingsOverride) error {
	path := settingsOverridePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	blob, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(blob, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
