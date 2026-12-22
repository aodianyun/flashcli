//go:build !windows

package inferexec

import "syscall"

// Exec replaces the current process with the infer interpreter.
func Exec(python string, argv, env []string) error {
	return syscall.Exec(python, argv, env)
}
