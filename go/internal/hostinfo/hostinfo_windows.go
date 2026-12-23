//go:build windows

package hostinfo

// Native Windows has no kernel-release file in the Linux /proc sense and is
// never WSL; both optional fields keep the cross-platform contract (empty/false).
func kernelRelease() string { return "" }
func isWSL() bool           { return false }
