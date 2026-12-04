package weights

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/aodianyun/flashcli/go/internal/diskfree"
	"github.com/aodianyun/flashcli/go/internal/progress"
)

// ensureSpace fails before a large download when the destination cannot hold
// the missing bytes. Best effort: an unknown free-space value never blocks.
func ensureSpace(dir string, need int64) error {
	if need <= 0 {
		return nil
	}
	free, err := diskfree.Free(dir)
	if err != nil || free <= 0 {
		return nil
	}
	if need <= free {
		return nil
	}
	return fmt.Errorf("not enough disk space for weights in %s: need %s more, %s free (free space or point FLASHCLI_HOME at another disk)",
		dir, progress.FormatBytes(need), progress.FormatBytes(free))
}

// missingBytes sums the bytes still missing for files under dir.
func missingBytes(dir string, files []remoteFile) int64 {
	var need int64
	for _, f := range files {
		if f.Size <= 0 {
			continue
		}
		path := filepath.Join(dir, filepath.FromSlash(f.Path))
		var have int64
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			have = info.Size()
		}
		if have < f.Size {
			need += f.Size - have
		}
	}
	return need
}
