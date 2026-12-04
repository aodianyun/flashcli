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

// Free returns the bytes available to the current user at path. A missing path
// is resolved through its nearest existing parent.
func Free(path string) (int64, error) {
	dir := path
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return 0, os.ErrNotExist
		}
		dir = parent
	}
	return free(dir)
}
