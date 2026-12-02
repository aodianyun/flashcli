//go:build !linux

package m314dl

import "os/exec"

// hardenServer is a no-op where Pdeathsig is unavailable; Close still stops
// the daemon on normal exits.
func hardenServer(*exec.Cmd) {}
