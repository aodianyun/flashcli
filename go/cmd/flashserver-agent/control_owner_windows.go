//go:build windows

package main

// chownGroup is a no-op on Windows; the control file inherits the user's
// %LOCALAPPDATA% ACL.
func chownGroup(_, _ string) error { return nil }
