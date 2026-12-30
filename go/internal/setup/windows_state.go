package setup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/device"
)

// Windows keeps its per-user state (client settings, the WSL distro marker and
// the setup log) under %LOCALAPPDATA%. Earlier releases used the "FlashServer"
// directory; rename it once so an upgrade keeps the existing state.
const (
	windowsStateDirName       = "flashcli-desktop"
	legacyWindowsStateDirName = "FlashServer"
)

// WindowsStateDir returns %LOCALAPPDATA%\flashcli-desktop, migrating the
// legacy directory on first use. It returns "" when LOCALAPPDATA is unset.
func WindowsStateDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return ""
	}
	dir := filepath.Join(base, windowsStateDirName)
	if _, err := os.Stat(dir); err == nil {
		return dir
	}
	legacy := filepath.Join(base, legacyWindowsStateDirName)
	if _, err := os.Stat(legacy); err != nil {
		return dir
	}
	if err := os.Rename(legacy, dir); err != nil {
		// A running client or an open setup log can hold a handle on the old
		// directory; keep using it so this run still works. The next run
		// retries the rename.
		return legacy
	}
	return dir
}

// WindowsStatePath joins parts under WindowsStateDir. It returns "" when
// LOCALAPPDATA is unset.
func WindowsStatePath(parts ...string) string {
	dir := WindowsStateDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(append([]string{dir}, parts...)...)
}

// windowsDeviceStorePath is the shared Windows-side persistent identity file
// used by native Windows and injected into Windows-managed WSL.
func windowsDeviceStorePath() string {
	if p := WindowsStatePath(device.StoreFileName); p != "" {
		return p
	}
	return device.DefaultStorePath()
}

func removeWindowsDeviceIdentityFile() {
	if p := windowsDeviceStorePath(); p != "" {
		_ = os.Remove(p)
	}
}

// ensureWindowsDeviceIdentity initializes/loads the shared Windows identity.
// Windows-managed WSL uses the Linux target facts only when creating the store
// for the first time; an existing store is never recomputed.
func ensureWindowsDeviceIdentity(ctx context.Context, linuxArch, preferredID, preferredSource string) (device.Result, error) {
	return device.EnsureIdentity(ctx, device.EnsureOptions{
		Path:            windowsDeviceStorePath(),
		EnvID:           os.Getenv("FLASHCLI_DEVICE_ID"),
		Facts:           device.HostFactsForTarget(ctx, "linux", linuxArch),
		PreferredID:     preferredID,
		PreferredSource: preferredSource,
	})
}

func defaultNativeWindowsHome() string {
	if home := os.Getenv("FLASHCLI_HOME"); home != "" {
		return home
	}
	return filepath.Join(userHome(), ".flashcli")
}

// nativeWindowsServerHome returns the runtime home an upgraded native install
// must keep using. Fresh installs default to the program directory; existing
// installs keep their recorded home, or the home derived from the legacy
// config's log_dir so old model caches are reused without moving anything.
func nativeWindowsServerHome(prefix, configPath string) string {
	if home := strings.TrimSpace(os.Getenv("FLASHCLI_HOME")); home != "" {
		return home
	}
	if p := WindowsStatePath("server-home.txt"); p != "" {
		if blob, err := os.ReadFile(p); err == nil {
			if home := strings.TrimSpace(string(blob)); home != "" {
				if safeNativeDataPath(home) {
					return home
				}
			}
		}
	}
	if data, err := os.ReadFile(configPath); err == nil {
		var prev struct {
			LogDir string `json:"log_dir"`
		}
		if json.Unmarshal(data, &prev) == nil {
			logDir := filepath.Clean(strings.TrimSpace(prev.LogDir))
			if filepath.Base(logDir) == "serve" && filepath.Base(filepath.Dir(logDir)) == "logs" {
				if home := filepath.Dir(filepath.Dir(logDir)); home != "" && home != "." && safeNativeDataPath(home) {
					return home
				}
			}
		}
	}
	return prefix
}

func recordNativeWindowsServerHome(home string) error {
	if p := WindowsStatePath("server-home.txt"); p != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(home+"\n"), 0o644)
	}
	return nil
}

func defaultNativeWindowsPrefix() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "Programs", "flashcli-server")
	}
	return filepath.Join(userHome(), "AppData", "Local", "Programs", "flashcli-server")
}

func defaultNativeWindowsConfigPath() string {
	if p := WindowsStatePath("config.json"); p != "" {
		return p
	}
	return filepath.Join(userHome(), ".flashcli", "flashserver", "config.json")
}

func defaultWindowsAgentControlPath() string {
	if p := WindowsStatePath("agent", "control.json"); p != "" {
		return p
	}
	return filepath.Join(userHome(), ".flashcli", "agent", "control.json")
}
