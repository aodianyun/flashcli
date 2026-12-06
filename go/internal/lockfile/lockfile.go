// Package lockfile provides a small cross-process advisory lock. It is used to
// serialize runtime mutations between the control Agent and flashserver-setup.
package lockfile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ErrBusy reports that another process holds the lock.
var ErrBusy = errors.New("runtime operation is already in progress")

type record struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
}

// Lock is a held cross-process lock.
type Lock struct {
	path string
	pid  int
}

// Acquire waits until the lock file can be created or ctx is cancelled. A lock
// older than staleAfter is treated as abandoned (for example after a crash).
func Acquire(ctx context.Context, path string, staleAfter time.Duration) (*Lock, error) {
	if staleAfter <= 0 {
		staleAfter = 2 * time.Hour
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	delay := 50 * time.Millisecond
	for {
		l, err := tryAcquire(path)
		if err == nil {
			return l, nil
		}
		if !errors.Is(err, ErrBusy) {
			return nil, err
		}
		if reclaimIfStale(path, staleAfter) {
			continue
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w: %s", ErrBusy, ctx.Err(), path)
		case <-time.After(delay):
		}
		if delay < time.Second {
			delay *= 2
		}
	}
}

func tryAcquire(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return nil, ErrBusy
		}
		return nil, err
	}
	pid := os.Getpid()
	data, _ := json.Marshal(record{PID: pid, Started: time.Now().UTC()})
	_, werr := f.Write(append(data, '\n'))
	cerr := f.Close()
	if werr != nil {
		_ = os.Remove(path)
		return nil, werr
	}
	if cerr != nil {
		_ = os.Remove(path)
		return nil, cerr
	}
	return &Lock{path: path, pid: pid}, nil
}

func staleRecord(path string, data []byte, staleAfter time.Duration) bool {
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil {
		// Unreadable lock: only reclaim after the file itself is old.
		info, ierr := os.Stat(path)
		return ierr == nil && time.Since(info.ModTime()) > staleAfter
	}
	// Never steal a lock from a live process just because it has been held for
	// a long time: a large install/upgrade can legitimately exceed staleAfter.
	if rec.PID > 0 {
		return !alive(rec.PID)
	}
	return !rec.Started.IsZero() && time.Since(rec.Started) > staleAfter
}

// readLockFile is a variable so tests can simulate a lock replaced between the
// stale check and the removal.
var readLockFile = os.ReadFile

// reclaimIfStale removes path only when the stale record it observed is still
// the one on disk. Re-reading immediately before the remove narrows the window
// in which a concurrent process could replace the stale lock with a fresh one.
func reclaimIfStale(path string, staleAfter time.Duration) bool {
	before, err := readLockFile(path)
	if err != nil || !staleRecord(path, before, staleAfter) {
		return false
	}
	after, err := readLockFile(path)
	if err != nil || !bytes.Equal(before, after) {
		return false
	}
	return os.Remove(path) == nil
}

// Release removes the lock if this process still owns it.
func (l *Lock) Release() {
	if l == nil || l.path == "" {
		return
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return
	}
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil || rec.PID != l.pid {
		return
	}
	_ = os.Remove(l.path)
}
