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
// diskFree is a variable so tests can prove the preflight runs before a
// transfer starts.
var diskFree = diskfree.Free

func ensureSpace(dir string, need int64) error {
	if need <= 0 {
		return nil
	}
	free, err := diskFree(dir)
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
		have := partialSize(path, f.Size)
		if have < f.Size {
			need += f.Size - have
		}
	}
	return need
}

// partialSize returns the bytes of path already on disk, including an
// in-flight single-stream download (.incomplete) and parallel chunks
// (.incomplete.partN). A resumed parallel download keeps the committed prefix
// in .incomplete and the remaining ranges in part files, so the two add up.
// The result is clamped to the expected size.
func partialSize(path string, size int64) int64 {
	var final, prefix, partBytes int64
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		final = info.Size()
	}
	if info, err := os.Stat(path + ".incomplete"); err == nil && !info.IsDir() {
		prefix = info.Size()
	}
	parts, _ := filepath.Glob(path + ".incomplete.part*")
	for _, part := range parts {
		if info, err := os.Stat(part); err == nil && !info.IsDir() {
			partBytes += info.Size()
		}
	}
	have := prefix + partBytes
	if final > have {
		have = final
	}
	if size > 0 && have > size {
		have = size
	}
	return have
}
