//go:build unix

package main

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// A termination signal must cancel the daemon and be recorded so the exit status
// can carry it (128+N, declared successful by the unit).
func TestWatchSignalsRecordsAndStops(t *testing.T) {
	stopped := make(chan struct{})
	w := watchSignals(func() { close(stopped) })
	defer w.close()

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop callback was not called")
	}
	if got := w.received(); got != syscall.SIGTERM {
		t.Fatalf("recorded signal = %v, want SIGTERM", got)
	}
}
