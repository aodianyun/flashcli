// Package hostinfo is the single cross-platform source of optional host OS
// facts used by the console and diagnostics. Platform mechanics live behind
// build-tagged adapters; callers never read /proc directly.
package hostinfo

// KernelRelease returns the host kernel release string when the platform
// exposes one, otherwise an empty string.
func KernelRelease() string { return kernelRelease() }

// IsWSL reports whether the current process runs inside Windows Subsystem for
// Linux. Native Windows is always false.
func IsWSL() bool { return isWSL() }
