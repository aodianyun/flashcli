//go:build linux

package runtimecontrol

import "github.com/aodianyun/flashcli/go/internal/autostart"

// autostartMarkerPath mirrors the file read by flashserver's /api/v1/system.
var autostartMarkerPath = autostart.LinuxMarkerPath

// NewAdapter returns the native Linux systemd adapter.
func NewAdapter(service, _ string) Adapter {
	a := newSystemdCore(service, serviceFlavorSystemd, execCommandRunner)
	a.markerPath = autostartMarkerPath
	return a
}
