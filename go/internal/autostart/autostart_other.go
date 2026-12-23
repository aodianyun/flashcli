//go:build !linux

package autostart

// SystemMarkerPath is the per-user native marker outside Linux.
func SystemMarkerPath(home string) string { return NativeMarkerPath(home, "") }
