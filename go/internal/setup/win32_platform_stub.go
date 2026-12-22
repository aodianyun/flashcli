//go:build !windows

package setup

import (
	"errors"
)

// trustedSystemExe resolves a Windows utility. Off Windows there is no system
// directory to protect, so the plain tool name is used (tests inject a fake
// command runner and real WSL setup never runs here).
func trustedSystemExe(name string) (string, error) {
	return sysExe(name), nil
}

func currentUserQualified() (string, error) {
	return "", errors.New("the Windows setup account is only available on Windows")
}
