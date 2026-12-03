//go:build !windows

package lockfile

import "syscall"

// alive reports whether pid is still running on Unix.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
