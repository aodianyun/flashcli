//go:build unix

package modelrun

import (
	"context"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// The serve child must not share the daemon's process group: a group signal
// aimed at "the model" would otherwise reach flashserver itself.
func TestChildRunsInItsOwnProcessGroup(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	configureChildProcess(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = killChild(cmd.Process)
		_ = cmd.Wait()
	})
	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if pgid != cmd.Process.Pid {
		t.Fatalf("child pgid = %d, want its own pid %d", pgid, cmd.Process.Pid)
	}
	if self := syscall.Getpgrp(); pgid == self {
		t.Fatalf("child shares the test process group %d", self)
	}
}

// Stop must reach the child and leave the supervising process alone.
func TestStopStopsOnlyTheChildGroup(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30")
	configureChildProcess(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	p := &process{cmd: cmd, done: make(chan struct{}), ref: "xym/demo:1"}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := time.Now()
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("stop took %s", elapsed)
	}
	waitGroupGone(t, pgid)
}

// The escalation path must kill the whole group, not just the leader: a shell
// that ignores SIGINT for background jobs leaves real worker children behind.
func TestKillChildStopsTheWholeGroup(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30 & sleep 30 & wait")
	configureChildProcess(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	if err := killChild(cmd.Process); err != nil {
		t.Fatalf("kill: %v", err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("leader did not exit after SIGKILL")
	}
	waitGroupGone(t, pgid)
}

func waitGroupGone(t *testing.T, pgid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		// Signal 0 probes group existence without delivering a signal.
		if err := syscall.Kill(-pgid, 0); err != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process group %d still has members", pgid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
