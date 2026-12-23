//go:build linux

package autostart

// SystemMarkerPath is the marker written by the Linux service control path.
func SystemMarkerPath(string) string { return LinuxMarkerPath }
