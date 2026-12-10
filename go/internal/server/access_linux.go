//go:build linux

package server

import "syscall"

// access(2) mode bits; the standard library does not export them.
const (
	accessExec  = 0x1
	accessWrite = 0x2
	accessRead  = 0x4
)

// accessModes reports the daemon account's effective access. Directories need
// read+execute to be useful (read lists entries, execute reaches them).
func accessModes(path string, isDir bool) (readable, writable bool) {
	if isDir {
		readable = syscall.Access(path, accessRead|accessExec) == nil
	} else {
		readable = syscall.Access(path, accessRead) == nil
	}
	writable = syscall.Access(path, accessWrite) == nil
	return readable, writable
}
