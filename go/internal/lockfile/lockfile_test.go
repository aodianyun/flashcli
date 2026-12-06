package lockfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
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

func TestStaleRecordKeepsLivePID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	blob := []byte(`{"pid":` + strconv.Itoa(os.Getpid()) + `,"started":"2000-01-01T00:00:00Z"}`)
	if staleRecord(path, blob, time.Minute) {
		t.Fatal("a live process's lock was treated as stale")
	}
}

func TestReclaimIfStaleKeepsReplacedLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	stale := []byte(`{"pid":999999,"started":"2000-01-01T00:00:00Z"}`)
	fresh := []byte(`{"pid":` + strconv.Itoa(os.Getpid()) + `,"started":"` + time.Now().UTC().Format(time.RFC3339Nano) + `"}`)
	if err := os.WriteFile(path, stale, 0o644); err != nil {
		t.Fatal(err)
	}
	old := readLockFile
	calls := 0
	readLockFile = func(string) ([]byte, error) {
		calls++
		if calls == 1 {
			return stale, nil
		}
		return fresh, nil
	}
	t.Cleanup(func() { readLockFile = old })

	if reclaimIfStale(path, time.Minute) {
		t.Fatal("reclaimIfStale removed a lock that had been replaced")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("replaced lock was removed: %v", err)
	}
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
