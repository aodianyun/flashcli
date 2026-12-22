//go:build windows

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/aodianyun/flashcli/go/internal/lockfile"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// acquireInstanceLock enforces one native flashserver per Windows user. The
// lock lives in the per-user FLASHCLI_HOME so separate Windows accounts keep
// independent instances while every app/desktop under one user shares one
// daemon.
func acquireInstanceLock() (func(), error) {
	path := filepath.Join(paths.Home(), "flashserver", "instance.lock")
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	lock, err := lockfile.Acquire(ctx, path, 2*time.Hour)
	if err != nil {
		return nil, fmt.Errorf("another flashserver is already running for this user (lock %s): %w", path, err)
	}
	return lock.Release, nil
}
