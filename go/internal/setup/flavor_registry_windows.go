//go:build windows

package setup

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

const (
	windowsUninstallRoot = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\`
	// Keep these identifiers in sync with installer/windows/*.iss AppId values.
	windowsWSLUninstallDesktop    = windowsUninstallRoot + `{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E21}_is1`
	windowsWSLUninstallServer     = windowsUninstallRoot + `{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E22}_is1`
	windowsNativeUninstallServer  = windowsUninstallRoot + `{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E23}_is1`
	windowsNativeUninstallDesktop = windowsUninstallRoot + `{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E24}_is1`
)

var windowsRegistryViews = []uint32{syscall.KEY_WOW64_64KEY, syscall.KEY_WOW64_32KEY}

func installedWindowsFlavorsRegistry() (windowsFlavorState, error) {
	var state windowsFlavorState
	// Isolated E2E runs point LOCALAPPDATA/FLASHCLI_HOME at temp directories;
	// they must not pick up a real host installation from the machine registry.
	if os.Getenv("FLASHCLI_WINDOWS_FLAVOR_PROBE") == "0" {
		return state, nil
	}
	wslKeys := []string{windowsWSLUninstallDesktop, windowsWSLUninstallServer}
	nativeKeys := []string{windowsNativeUninstallServer, windowsNativeUninstallDesktop}
	wsl, err := windowsRegistryAnyKey(syscall.Handle(syscall.HKEY_LOCAL_MACHINE), wslKeys)
	if err != nil {
		return state, err
	}
	state.WSL = wsl
	nativeUser, err := windowsRegistryAnyKey(syscall.Handle(syscall.HKEY_CURRENT_USER), nativeKeys)
	if err != nil {
		return state, err
	}
	nativeMachine, err := windowsRegistryAnyKey(syscall.Handle(syscall.HKEY_LOCAL_MACHINE), nativeKeys)
	if err != nil {
		return state, err
	}
	state.Native = nativeUser || nativeMachine
	return state, nil
}

func windowsRegistryKeyExists(root syscall.Handle, path string, view uint32) (bool, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(root, name, 0, syscall.KEY_QUERY_VALUE|view, &key); err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.ERROR_PATH_NOT_FOUND) {
			return false, nil
		}
		return false, fmt.Errorf("open registry key %s: %w", path, err)
	}
	_ = syscall.RegCloseKey(key)
	return true, nil
}

func windowsRegistryAnyKey(root syscall.Handle, paths []string) (bool, error) {
	for _, path := range paths {
		for _, view := range windowsRegistryViews {
			exists, err := windowsRegistryKeyExists(root, path, view)
			if err != nil {
				return false, err
			}
			if exists {
				return true, nil
			}
		}
	}
	return false, nil
}
