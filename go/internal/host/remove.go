package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// ErrNotCached reports that a ref has no cached bundle marker (nothing to
// remove). Unload treats it as an idempotent success.
var ErrNotCached = errors.New("model is not cached")

// RemoveResult reports what was removed for one model reference.
type RemoveResult struct {
	Ref           string `json:"ref"`
	Removed       bool   `json:"removed"`
	FreedBytes    int64  `json:"freed_bytes"`
	SharedBundle  bool   `json:"shared_bundle,omitempty"`
	SharedWeights bool   `json:"shared_weights,omitempty"`
	SharedRuntime bool   `json:"shared_runtime,omitempty"`
}

// RemoveCachedRef deletes the cached bundle/weights/runtime/runtime-cache for
// every marker of ref. The original bundle source (for local dev bundles) is
// never touched; only the canonical cache directories under FLASHCLI_HOME are
// removed. Shared weights or bundle trees used by another cached ref are kept.
func RemoveCachedRef(ref string) (RemoveResult, error) {
	return removeCachedRef(ref, true)
}

func removeCachedRef(ref string, includeRuntimeCache bool) (RemoveResult, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return RemoveResult{}, fmt.Errorf("ref is required")
	}
	targets, others := splitMarkers(Markers(), ref)
	if len(targets) == 0 {
		// Keep the message free of the internal ref: unload/clean expose it to
		// API clients, which address models by model id.
		return RemoveResult{}, ErrNotCached
	}

	bundlesRoot := paths.Bundles()
	sharedBundles, sharedWeights, sharedRuntimes := sharedCacheKeys(others)
	rtIndex := readRuntimeIndex()
	res := RemoveResult{Ref: ref, Removed: true}
	for _, marker := range targets {
		key := stringValue(marker["cache_key"])
		if key == "" {
			continue
		}
		bundleDir := filepath.Join(bundlesRoot, filepath.FromSlash(key))
		if sharedBundles[key] {
			res.SharedBundle = true
			if safeUnder(bundlesRoot, bundleDir) {
				_ = os.Remove(filepath.Join(bundleDir, flashhub.MarkerName))
			}
		}
		for _, weightsKey := range markerWeightsKeys(marker, key, stringValue(marker["bundle_root"])) {
			if weightsKey != "" && sharedWeights[weightsKey] {
				res.SharedWeights = true
			}
		}
		if runtimeID := markerRuntimeID(marker, rtIndex); runtimeID != "" && sharedRuntimes[runtimeID] {
			res.SharedRuntime = true
		}
	}

	paths := RefPaths(ref, true)
	if !includeRuntimeCache {
		paths = excludeRuntimeCachePaths(paths)
	}
	freed, err := RemovePaths(paths)
	InvalidateCaches()
	if err != nil {
		return res, err
	}
	res.FreedBytes = freed
	return res, nil
}

// excludeRuntimeCachePaths drops derived runtime-cache paths from a cleanup
// list (shared cache clean removes model cache entries but not derived data).
func excludeRuntimeCachePaths(paths []string) []string {
	root := RuntimeCacheRoot()
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == root || safeUnder(root, path) {
			continue
		}
		out = append(out, path)
	}
	return out
}

// safeUnder reports whether path stays inside root after cleaning.
func safeUnder(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
