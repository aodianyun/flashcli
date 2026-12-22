package main

import (
	"syscall"
	"testing"
)

// The re-raised signal must map to the shell's 128+N convention.
func TestExitCodeForSignal(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		want int
	}{
		{syscall.SIGINT, 130},
		{syscall.SIGTERM, 143},
		{syscall.SIGHUP, 129},
	} {
		if got := exitCodeForSignal(tc.sig); got != tc.want {
			t.Fatalf("exitCodeForSignal(%v) = %d, want %d", tc.sig, got, tc.want)
		}
	}
}
