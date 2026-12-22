//go:build windows

package winjob

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestJobTerminatesProcessTree(t *testing.T) {
	job, err := New(true)
	if err != nil {
		t.Fatalf("new job: %v", err)
	}
	defer job.Close()
	// cmd.exe starts a child ping; terminating the job must kill both.
	cmd := exec.Command("cmd.exe", "/c", "ping -n 30 127.0.0.1 >NUL")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	if err := job.Assign(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("assign: %v", err)
	}
	if err := job.Terminate(); err != nil {
		t.Fatalf("terminate: %v", err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("job termination did not stop the process tree")
	}
}
