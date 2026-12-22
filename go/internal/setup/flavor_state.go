package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const windowsInstalledFlavorMarker = "installed-flavor.txt"

var readInstalledWindowsFlavors = installedWindowsFlavors

func writeWindowsInstalledFlavor(flavor string) error {
	if flavor != "native" && flavor != "wsl" {
		return fmt.Errorf("invalid Windows FlashServer flavor %q", flavor)
	}
	path := WindowsStatePath(windowsInstalledFlavorMarker)
	if path == "" {
		return errors.New("LOCALAPPDATA is not set; cannot record the installed Windows FlashServer flavor")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(flavor+"\n"), 0o600)
}

func readWindowsInstalledFlavor() string {
	path := WindowsStatePath(windowsInstalledFlavorMarker)
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	flavor := strings.TrimSpace(string(data))
	if flavor != "native" && flavor != "wsl" {
		return ""
	}
	return flavor
}

func clearWindowsInstalledFlavor(flavor string) error {
	if readWindowsInstalledFlavor() != flavor {
		return nil
	}
	path := WindowsStatePath(windowsInstalledFlavorMarker)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// nativeWindowsInstallOnDiskPresent covers CLI-only installs that predate the
// flavor marker or never created an Inno uninstall record.
func nativeWindowsInstallOnDiskPresent() bool {
	// The agent wrapper (agent/flashserver-agent.vbs) is shared with the WSL
	// flavor and is not evidence of a native install. Only the native binary
	// plus its config are native-specific.
	return fileExists(filepath.Join(defaultNativeWindowsPrefix(), "flashserver.exe")) &&
		fileExists(defaultNativeWindowsConfigPath())
}

func wslWindowsInstallOnDiskPresent() bool {
	return fileExists(WindowsStatePath("wsl-keepalive.vbs"))
}

func installedWindowsFlavors() (windowsFlavorState, error) {
	state, err := installedWindowsFlavorsRegistry()
	if err != nil {
		return state, err
	}
	switch readWindowsInstalledFlavor() {
	case "native":
		state.Native = true
	case "wsl":
		state.WSL = true
	}
	if !state.Native && nativeWindowsInstallOnDiskPresent() {
		state.Native = true
	}
	if !state.WSL && wslWindowsInstallOnDiskPresent() {
		state.WSL = true
	}
	return state, nil
}

func guardWindowsFlavorChoice(env Env, backend string, opts Options) error {
	if env.OS != "windows" || !isInstallOrRepair(opts) {
		return nil
	}
	state, err := readInstalledWindowsFlavors()
	if err != nil {
		return fmt.Errorf("inspect installed FlashServer flavors: %w", err)
	}
	return validateWindowsFlavorChoice(state, backend, opts)
}
