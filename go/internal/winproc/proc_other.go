//go:build !windows

// Package winproc verifies the executable behind a Windows process ID before
// callers terminate a process recorded in a PID file.
package winproc

import "errors"

// ErrUnsupported is returned on platforms without Windows process identity.
var ErrUnsupported = errors.New("Windows process identity is only supported on Windows")

// ImagePath is unavailable outside Windows.
func ImagePath(int) (string, error) {
	return "", ErrUnsupported
}

// MatchesExecutable is unavailable outside Windows.
func MatchesExecutable(int, string) (bool, error) {
	return false, ErrUnsupported
}
