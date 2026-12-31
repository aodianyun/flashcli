// Package diskfree reports free space on the filesystem holding a path.
//
// It is best effort: callers treat an error as "unknown" and continue. The
// check exists to fail a large download early with a clear message instead of
// an ENOSPC halfway through.
package diskfree

import (
	"os"
	"path/filepath"
)

// Space is the total, used, and free capacity of one filesystem.
type Space struct {
	Total int64 `json:"total_bytes"`
	Used  int64 `json:"used_bytes"`
	Free  int64 `json:"free_bytes"`
}

// Free returns the bytes available to the current user at path. A missing path
// is resolved through its nearest existing parent.
func Free(path string) (int64, error) {
	dir, err := resolveDir(path)
	if err != nil {
		return 0, err
	}
	return free(dir)
}

// Usage returns total, used, and free bytes for the filesystem holding path. A
// missing path is resolved through its nearest existing parent.
func Usage(path string) (Space, error) {
	dir, err := resolveDir(path)
	if err != nil {
		return Space{}, err
	}
	return space(dir)
}

func resolveDir(path string) (string, error) {
	dir := path
	for {
		if _, err := os.Stat(dir); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}
