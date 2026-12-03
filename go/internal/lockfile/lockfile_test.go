package lockfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	l, err := Acquire(context.Background(), path, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("lock file missing: %v", err)
	}
	l.Release()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("lock file still exists: %v", err)
	}
}

func TestAcquireBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	held, err := Acquire(context.Background(), path, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := Acquire(ctx, path, time.Minute); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
}

func TestAcquireReclaimsStale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	if err := os.WriteFile(path, []byte(`{"pid":999999,"started":"2000-01-01T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(context.Background(), path, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
}

func TestAcquireReclaimsDeadPIDWithRecentTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	// A live-looking timestamp but a PID that cannot exist: the liveness check
	// must reclaim it instead of waiting for staleAfter.
	blob := []byte(`{"pid":999999,"started":"` + time.Now().UTC().Format(time.RFC3339Nano) + `"}`)
	if err := os.WriteFile(path, blob, 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(context.Background(), path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
}

func TestAcquireReclaimsUnreadableOldLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	if err := os.WriteFile(path, []byte("not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(context.Background(), path, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
}

func TestReleaseKeepsForeignLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	if err := os.WriteFile(path, []byte(`{"pid":1,"started":"2000-01-01T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	(&Lock{path: path, pid: os.Getpid()}).Release()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("foreign lock was removed: %v", err)
	}
}
