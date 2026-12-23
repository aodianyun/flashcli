// Package installmeta reads and writes the marker that describes a standalone
// flashcli installation. The marker lives next to the real executable (never
// on PATH) and records where the program is installed and which data home it
// owns. Legacy unmarked copies are handled by callers as standalone installs.
package installmeta

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	// MarkerName is the per-install ownership marker beside the executable.
	MarkerName = ".flashcli-standalone.json"
	// OwnerStandalone identifies an installation owned by the standalone CLI.
	OwnerStandalone = "standalone"
)

// Marker is persisted as JSON beside the standalone CLI binary.
type Marker struct {
	Schema      int    `json:"schema"`
	Owner       string `json:"owner"`
	Version     string `json:"version,omitempty"`
	InstallRoot string `json:"install_root,omitempty"`
	HomeDir     string `json:"home_dir,omitempty"`
}

// Path returns the marker path for a real executable path.
func Path(exe string) string {
	return filepath.Join(filepath.Dir(exe), MarkerName)
}

// Load reads a marker. A missing or malformed marker is returned as an error so
// callers can fall back to legacy unmarked behavior instead of trusting it.
func Load(path string) (*Marker, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Marker
	if err := json.Unmarshal(blob, &m); err != nil {
		return nil, err
	}
	if m.Owner != OwnerStandalone {
		return nil, errors.New("not a standalone flashcli installation marker")
	}
	if (m.InstallRoot != "" && !filepath.IsAbs(m.InstallRoot)) ||
		(m.HomeDir != "" && !filepath.IsAbs(m.HomeDir)) {
		return nil, errors.New("standalone flashcli installation marker paths must be absolute")
	}
	return &m, nil
}

// Save writes the marker atomically.
func Save(path string, m Marker) error {
	if m.Schema == 0 {
		m.Schema = 1
	}
	if m.Owner == "" {
		m.Owner = OwnerStandalone
	}
	blob, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(blob, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// MarkerDirHome is a convenience for paths/home resolution. It only trusts a
// valid standalone marker next to exe.
func MarkerDirHome(exe string) string {
	m, err := Load(Path(exe))
	if err != nil || strings.TrimSpace(m.HomeDir) == "" || !filepath.IsAbs(m.HomeDir) {
		return ""
	}
	return filepath.Clean(m.HomeDir)
}
