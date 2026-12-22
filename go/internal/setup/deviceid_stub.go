//go:build !windows

package setup

import "context"

// windowsDeviceID derives the Windows host device id for WSL injection. Off
// Windows there is no Windows host to describe; real WSL setup never runs.
func windowsDeviceID(context.Context, string) string { return "" }
