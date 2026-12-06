package host

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/modelref"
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
	return CleanSharedCachesForDevice(targets, modelref.DeviceTag(strings.TrimSpace(os.Getenv("FLASHCLI_DEVICE_ID"))))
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
	for _, path := range pathsToRemove {
		if !safeUnder(paths.Home(), path) {
			return 0, fmt.Errorf("refusing to remove %s", path)
		}
		if err := os.RemoveAll(path); err != nil {
			return 0, err
		}
	}
	freed := before - storageTotal()
	if freed < 0 {
		freed = 0
	}
	return freed, nil
}

func storageTotal() int64 {
	var total int64
	for _, area := range Storage() {
		total += area.Bytes
	}
	return total
}
