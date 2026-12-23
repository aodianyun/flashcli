//go:build !linux && !windows

package hostinfo

func kernelRelease() string { return "" }
func isWSL() bool           { return false }
