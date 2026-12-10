//go:build unix

package modelrun

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// configureChildProcess starts the serve child as the leader of its own process
// group. `flashcli serve` re-execs into the bundle interpreter, so the group is
// exactly "this model": the child, its interpreter, and any helper it spawns.
//
// Without this the child inherits the daemon's process group and every
// group-wide signal (a terminal, a driver, a killpg from a helper) reaches the
// scheduler too: stopping one model could take the whole daemon down.
func configureChildProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// interruptChild asks the child's process group to stop (SIGINT, the signal the
// serve child turns into a graceful shutdown). The group leader pid doubles as
// the group id because configureChildProcess made the child its own leader.
func interruptChild(p *os.Process) error {
	if p == nil || p.Pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-p.Pid, syscall.SIGINT); err == nil {
		return nil
	} else if !errors.Is(err, syscall.ESRCH) {
		// The child may have dropped out of its group (or the group is gone);
		// fall back to the process itself instead of giving up on the stop.
		return p.Signal(os.Interrupt)
	}
	return nil
}

// killChild force-stops the child's process group.
func killChild(p *os.Process) error {
	if p == nil || p.Pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-p.Pid, syscall.SIGKILL); err == nil {
		return nil
	} else if !errors.Is(err, syscall.ESRCH) {
		return p.Kill()
	}
	return nil
}
