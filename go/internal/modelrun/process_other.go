//go:build !unix && !windows

package modelrun

import (
	"os"
	"os/exec"
)

// configureChildProcess is a no-op where process groups are not available.
func configureChildProcess(*exec.Cmd) {}

// interruptChild asks the child to stop. Windows cannot deliver SIGINT through
// os.Process, so this mirrors the historical behavior: the signal is attempted,
// and killChild escalates after the grace period.
func interruptChild(p *os.Process) error {
	if p == nil {
		return nil
	}
	return p.Signal(os.Interrupt)
}

// killChild force-stops the child.
func killChild(p *os.Process) error {
	if p == nil {
		return nil
	}
	return p.Kill()
}
