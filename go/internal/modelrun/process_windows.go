//go:build windows

package modelrun

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"github.com/aodianyun/flashcli/go/internal/winjob"
)

// Windows child processes are owned through CREATE_NO_WINDOW/HideWindow so a
// resident flashserver never flashes a console window for every model start.
// configureChildProcess keeps the default process group; stop kills the whole
// tree explicitly through taskkill.
func configureChildProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}

// attachTreeJob places the serve child (and every process it starts later) in
// a kill-on-close Job Object. Closing the job on daemon exit or Terminate on
// stop kills the whole model tree without relying on taskkill lookups.
func (p *process) attachTreeJob() {
	if p.cmd == nil || p.cmd.Process == nil {
		return
	}
	job, err := winjob.New(true)
	if err != nil {
		return
	}
	if err := job.Assign(p.cmd.Process.Pid); err != nil {
		_ = job.Close()
		return
	}
	p.job = job
}

// interruptChild cannot deliver a graceful console signal to a hidden
// console-less Windows child, so stop directly terminates its process tree.
func interruptChild(p *os.Process) error {
	return killChild(p)
}

func killChild(p *os.Process) error {
	if p == nil || p.Pid <= 0 {
		return nil
	}
	cmd := exec.Command("taskkill.exe", "/PID", strconv.Itoa(p.Pid), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
	if err := p.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}
