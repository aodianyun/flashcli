//go:build linux

package runtimecontrol

// autostartMarkerPath mirrors the file read by flashserver's /api/v1/system.
var autostartMarkerPath = "/etc/flashserver/autostart"

// NewAdapter returns the native Linux systemd adapter.
func NewAdapter(service, _ string) Adapter {
	a := newSystemdCore(service, serviceFlavorSystemd, execCommandRunner)
	a.markerPath = autostartMarkerPath
	return a
}
