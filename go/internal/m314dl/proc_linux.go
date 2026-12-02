//go:build linux

package m314dl

import (
	"os/exec"
	"syscall"
)

// hardenServer makes the RPC daemon die with flashcli even after a hard crash.
// Its job children already carry Pdeathsig, so they die with it in turn.
func hardenServer(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Pdeathsig: syscall.SIGKILL,
		Setpgid:   true,
	}
}
