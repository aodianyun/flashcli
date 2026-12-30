//go:build windows

package device

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

// DefaultStorePath returns the shared per-user Windows state identity path.
// Native Windows and Windows-managed WSL use the same file so one host keeps
// one device_id across flavor changes and WSL re-creation.
func DefaultStorePath() string {
	if base := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); base != "" {
		dir := filepath.Join(base, "flashcli-desktop")
		if _, err := os.Stat(dir); err != nil {
			// Keep using a legacy state directory that could not be renamed yet.
			legacy := filepath.Join(base, "FlashServer")
			if info, lerr := os.Stat(legacy); lerr == nil && info.IsDir() {
				dir = legacy
			}
		}
		return filepath.Join(dir, StoreFileName)
	}
	return StorePathInHome(paths.Home())
}
