//go:build windows

package runtimecontrol

import (
	"context"
	"os"
	"path/filepath"
)

// NewAdapter returns the Windows adapter that controls the systemd unit inside
// the shared WSL distribution.
func NewAdapter(service, distro string) Adapter {
	if distro == "" {
		distro = "flashserver_ubuntu"
	}
	a := newSystemdCore(service, serviceFlavorWSL, nil)
	a.distro = distro
	a.runHost = execCommandRunner
	a.hostExec = wslExe
	a.run = func(ctx context.Context, name string, args ...string) commandOutcome {
		return execCommandRunner(ctx, wslExe(), wslGuestArgs(distro, name, args...)...)
	}
	return a
}

// wslExe returns the absolute path to wsl.exe. Go refuses executables found
// through a relative PATH entry (ErrDot), and a scheduled task/PowerShell
// wrapper can have a different PATH than the installer.
func wslExe() string {
	return resolveWSLExecutable(os.Getenv("SystemRoot"), func(root string) string {
		return filepath.Join(root, "System32", "wsl.exe")
	}, func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	})
}
