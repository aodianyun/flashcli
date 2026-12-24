package host

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/deviceid"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// SharedCacheTargets are the user-facing cleanup targets. Model data is a
// separate target (`stale_models`) because it is version/device scoped; the
// `cache` target also removes old-device model data.
func SharedCacheTargets() []string {
	return []string{"cache", "stale_models"}
}

// SharedCachePaths returns the filesystem roots removed by a logical target.
// `cache` groups re-downloadable tooling: download cache, base Python, and uv.
// Model runtimes and bundles are removed by CleanStaleModelCache/RemoveCachedRef.
func SharedCachePaths(name string) ([]string, bool) {
	switch strings.TrimSpace(name) {
	case "cache":
		return []string{
			filepath.Join(paths.Home(), "cache"),
			filepath.Join(paths.Home(), "python"),
			filepath.Join(paths.Home(), "tools"),
		}, true
	// Legacy API targets kept for compatibility with older clients.
	case "python":
		return []string{filepath.Join(paths.Home(), "python")}, true
	case "tools":
		return []string{filepath.Join(paths.Home(), "tools")}, true
	}
	return nil, false
}

// CleanSharedCaches removes the selected shared storage areas and returns the
// unique bytes freed. It uses FLASHCLI_DEVICE_ID (when set) to scope old-device
// model cleanup; the daemon uses CleanSharedCachesForDevice.
func CleanSharedCaches(targets []string) (int64, error) {
	return CleanSharedCachesForDevice(targets, deviceid.Tag(strings.TrimSpace(os.Getenv("FLASHCLI_DEVICE_ID"))))
}

// CleanSharedCachesForDevice removes shared caches and, for the `cache` or
// `stale_models` target, cached model data from another device or unidentifiable
// legacy markers. Assets still referenced by the current device are kept.
func CleanSharedCachesForDevice(targets []string, deviceTag string) (int64, error) {
	seenTarget := map[string]bool{}
	seenPath := map[string]bool{}
	var pathsToRemove []string
	cleanStale := false
	sharedTarget := false
	for _, target := range targets {
		target = strings.TrimSpace(target)
		if target == "" || seenTarget[target] {
			continue
		}
		if target == "stale_models" {
			seenTarget[target] = true
			cleanStale = true
			continue
		}
		targetPaths, ok := SharedCachePaths(target)
		if !ok {
			return 0, fmt.Errorf("unknown cache target %q", target)
		}
		seenTarget[target] = true
		sharedTarget = true
		if target == "cache" {
			cleanStale = true
		}
		for _, path := range targetPaths {
			if !seenPath[path] {
				seenPath[path] = true
				pathsToRemove = append(pathsToRemove, path)
			}
		}
	}
	if !sharedTarget && !cleanStale {
		return 0, fmt.Errorf("targets is required")
	}
	var total int64
	if len(pathsToRemove) > 0 {
		freed, err := RemovePaths(pathsToRemove)
		if err != nil {
			return total, err
		}
		total += freed
	}
	if cleanStale {
		freed, err := CleanStaleModelCache(deviceTag)
		if err != nil {
			return total, err
		}
		total += freed
	}
	return total, nil
}

// RemovePaths removes cache paths under FLASHCLI_HOME and returns the unique
// bytes freed. Both flashcli and flashserver use this for cleanup.
func RemovePaths(pathsToRemove []string) (int64, error) {
	before := storageTotal()
	if err := RemovePathsWithoutAccounting(pathsToRemove); err != nil {
		return 0, err
	}
	freed := before - storageTotal()
	if freed < 0 {
		freed = 0
	}
	return freed, nil
}

// RemovePathsWithoutAccounting removes cache paths under FLASHCLI_HOME without
// scanning the rest of the storage for before/after accounting. CLI cleanup
// discards the freed-byte result, so paying for two full-home allocated-size
// walks (on Windows, two metadata queries per file) is pure latency. APIs that
// return freed_bytes use RemovePaths and keep that accounting.
func RemovePathsWithoutAccounting(pathsToRemove []string) error {
	return RemovePathsWithProgress(pathsToRemove, nil)
}

// RemovePathsWithProgress removes cache paths synchronously without
// before/after whole-storage accounting. onProgress, when non-nil, receives
// monotonic completed/total entry counts after the initial count and after
// each unlinked file or directory. It returns only after physical deletion has
// been attempted for every entry; entries that could not be removed remain for
// the caller when an error is returned.
func RemovePathsWithProgress(pathsToRemove []string, onProgress func(done, total int64)) error {
	for _, path := range pathsToRemove {
		if !safeUnder(paths.Home(), path) {
			return fmt.Errorf("refusing to remove %s", path)
		}
	}
	if onProgress == nil {
		for _, path := range pathsToRemove {
			if err := removeTree(path, nil); err != nil {
				return err
			}
		}
		return nil
	}
	total := countRemovalEntries(pathsToRemove)
	done := int64(0)
	onProgress(done, total)
	for _, path := range pathsToRemove {
		if err := removeTree(path, func() {
			done++
			onProgress(done, total)
		}); err != nil {
			return err
		}
	}
	if done < total {
		done = total
		onProgress(done, total)
	}
	return nil
}

func countRemovalEntries(pathsToRemove []string) int64 {
	var total int64
	for _, root := range pathsToRemove {
		_ = filepath.WalkDir(root, func(_ string, _ fs.DirEntry, err error) error {
			if err == nil {
				total++
			}
			return nil
		})
	}
	return total
}

// removeTree mirrors os.RemoveAll's depth-first, symlink-safe behavior while
// reporting each successful unlink. It removes files (including read-only
// files via os.Remove's Windows handling), then their parent directories.
func removeTree(root string, onRemoved func()) error {
	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(root); err != nil && !os.IsNotExist(err) {
			return err
		}
		if onRemoved != nil {
			onRemoved()
		}
		return nil
	}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var firstErr error
	for _, entry := range entries {
		if err := removeTree(filepath.Join(root, entry.Name()), onRemoved); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := os.Remove(root); err != nil && !os.IsNotExist(err) {
		if firstErr == nil {
			firstErr = err
		}
	} else if err == nil && onRemoved != nil {
		onRemoved()
	}
	return firstErr
}

func storageTotal() int64 {
	var total int64
	for _, area := range Storage() {
		total += area.Bytes
	}
	return total
}
