//go:build !linux && !windows

package device

// hostCPUModel has no portable CPU-brand source on this platform.
func hostCPUModel() string { return "" }
