//go:build !windows

package setup

func nativeProcessAlive(int) bool { return false }
