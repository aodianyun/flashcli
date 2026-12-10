package modelrun

import (
	"errors"
	"testing"
	"time"
)

func TestWaitReapedReturnsWhenTheChildExits(t *testing.T) {
	done := make(chan struct{})
	close(done)
	if err := waitReaped(done, time.Second); err != nil {
		t.Fatalf("waitReaped = %v, want nil", err)
	}
}

// A child stuck in an uninterruptible call ignores SIGKILL; the stop must give up
// after the grace period instead of holding the model's loading latch forever.
func TestWaitReapedIsBounded(t *testing.T) {
	done := make(chan struct{}) // never closed
	started := time.Now()
	err := waitReaped(done, 20*time.Millisecond)
	if !errors.Is(err, errChildNotReaped) {
		t.Fatalf("waitReaped = %v, want errChildNotReaped", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("waitReaped blocked for %s", elapsed)
	}
}
