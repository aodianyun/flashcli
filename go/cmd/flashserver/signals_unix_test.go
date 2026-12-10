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

// The re-raised signal must map to the shell's 128+N convention.
func TestExitCodeForSignal(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		want int
	}{
		{syscall.SIGINT, 130},
		{syscall.SIGTERM, 143},
	} {
		if got := exitCodeForSignal(tc.sig); got != tc.want {
			t.Fatalf("exitCodeForSignal(%v) = %d, want %d", tc.sig, got, tc.want)
		}
	}
}
