package host

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/diskfree"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/progress"
	"github.com/aodianyun/flashcli/go/internal/weights"
)

// runtimeCacheDiskFree is replaceable in tests.
var runtimeCacheDiskFree = diskfree.Free

// RuntimeCacheStatus is the shared view of one bundle's derived runtime cache.
type RuntimeCacheStatus struct {
	Declared      bool   `json:"declared"`
	Key           string `json:"key,omitempty"`
	Path          string `json:"path,omitempty"`
	Bytes         int64  `json:"bytes"`
	CapacityBytes int64  `json:"capacity_bytes,omitempty"`
	OverCapacity  bool   `json:"over_capacity,omitempty"`
}

// RuntimeCacheRoot returns the shared root for all bundle-owned derived caches.
func RuntimeCacheRoot() string {
	return filepath.Join(paths.Models(), "derived")
}

// validRuntimeCacheKey restricts cache keys to relative forward-slash paths
// without traversal or platform-specific separators.
func validRuntimeCacheKey(key string) bool {
	if key == "" || strings.ContainsAny(key, "\\:\x00") || filepath.IsAbs(key) {
		return false
	}
	for _, part := range strings.Split(key, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	clean := filepath.Clean(filepath.FromSlash(key))
	return clean != "." && clean != ".."
}

// RuntimeCacheDirForKey returns the derived cache directory for a bundle cache
// key (CacheKeyFor / marker cache_key). Invalid keys return "".
func RuntimeCacheDirForKey(key string) string {
	if !validRuntimeCacheKey(key) {
		return ""
	}
	return filepath.Join(RuntimeCacheRoot(), filepath.FromSlash(key))
}

// RuntimeCacheKey returns the per-ref/version derived cache key for a bundle.
func RuntimeCacheKey(m *manifest.Manifest, version string) string {
	if m == nil || m.Root == "" {
		return ""
	}
	return weights.CacheKeyFor(m, version)
}

// RuntimeCacheDir returns the derived cache directory for a bundle manifest.
func RuntimeCacheDir(m *manifest.Manifest, version string) string {
	key := RuntimeCacheKey(m, version)
	if key == "" {
		return ""
	}
	return RuntimeCacheDirForKey(key)
}

// isLinkLike reports whether mode/path is a symlink, or (on Windows) a
// directory junction. Go's os.Lstat marks junctions as ModeIrregular rather
// than ModeSymlink, but os.Readlink resolves them.
func isLinkLike(path string, mode os.FileMode) bool {
	if mode&os.ModeSymlink != 0 {
		return true
	}
	if mode&os.ModeIrregular != 0 {
		if _, err := os.Readlink(path); err == nil {
			return true
		}
	}
	return false
}

// runtimeCacheRootResolved returns the canonical derived root only when the
// on-disk layout is a real directory chain without symlinks.
func runtimeCacheRootResolved() (resolvedRoot string, resolvedModels string, ok bool) {
	modelsRoot := paths.Models()
	resolvedModels, err := filepath.EvalSymlinks(modelsRoot)
	if err != nil {
		return "", "", false
	}
	root := RuntimeCacheRoot()
	if !safeUnder(modelsRoot, root) {
		return "", "", false
	}
	info, err := os.Lstat(root)
	if err != nil || isLinkLike(root, info.Mode()) || !info.IsDir() {
		return "", "", false
	}
	resolvedRoot, err = filepath.EvalSymlinks(root)
	if err != nil || !safeUnder(resolvedModels, resolvedRoot) || resolvedRoot == resolvedModels {
		return "", "", false
	}
	return resolvedRoot, resolvedModels, true
}

// runtimeCacheContainedPath returns key's existing directory only when every
// path component is a real directory under models/derived (no symlink escape).
func runtimeCacheContainedPath(key string) string {
	dir := RuntimeCacheDirForKey(key)
	if dir == "" {
		return ""
	}
	resolvedRoot, _, ok := runtimeCacheRootResolved()
	if !ok {
		return ""
	}
	cur := RuntimeCacheRoot()
	for _, part := range strings.Split(key, "/") {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil || isLinkLike(cur, info.Mode()) || !info.IsDir() {
			return ""
		}
	}
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil || !safeUnder(resolvedRoot, resolvedDir) {
		return ""
	}
	return dir
}

func runtimeCacheDirSizeForKey(key string) int64 {
	dir := runtimeCacheContainedPath(key)
	if dir == "" {
		return 0
	}
	return dirSize(dir)
}

// derivedCacheKeysOnDisk enumerates <bundle>/<version> directories under
// models/derived without following symlinks.
func derivedCacheKeysOnDisk() []string {
	if _, _, ok := runtimeCacheRootResolved(); !ok {
		return nil
	}
	root := RuntimeCacheRoot()
	bundles, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var keys []string
	for _, bundleEntry := range bundles {
		if !bundleEntry.IsDir() || isLinkLike(filepath.Join(root, bundleEntry.Name()), bundleEntry.Type()) {
			continue
		}
		versions, err := os.ReadDir(filepath.Join(root, bundleEntry.Name()))
		if err != nil {
			continue
		}
		for _, versionEntry := range versions {
			if !versionEntry.IsDir() || isLinkLike(filepath.Join(root, bundleEntry.Name(), versionEntry.Name()), versionEntry.Type()) {
				continue
			}
			key := bundleEntry.Name() + "/" + versionEntry.Name()
			if runtimeCacheContainedPath(key) != "" {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// RuntimeCacheStatusForKey computes the current derived-cache status for key.
func RuntimeCacheStatusForKey(key string, capacity int64, declared bool) RuntimeCacheStatus {
	st := RuntimeCacheStatus{
		Declared:      declared,
		Key:           key,
		CapacityBytes: capacity,
	}
	if key == "" {
		return st
	}
	st.Path = RuntimeCacheDirForKey(key)
	if st.Path == "" {
		return st
	}
	st.Bytes = runtimeCacheDirSizeForKey(key)
	st.OverCapacity = declared && capacity > 0 && st.Bytes > capacity
	return st
}

// RuntimeCacheStatusFor computes status from the manifest declaration.
func RuntimeCacheStatusFor(m *manifest.Manifest, version string) RuntimeCacheStatus {
	key := RuntimeCacheKey(m, version)
	declared := m != nil && m.HasRuntimeCache()
	cap, _ := m.RuntimeCacheCapacityBytes()
	return RuntimeCacheStatusForKey(key, cap, declared)
}

// RuntimeCacheStatusForDisplay resolves the selected v4 environment overlay on
// a best-effort basis, then computes the derived-cache status. It is for
// read-only CLI/API views; admission uses EnsureRuntimeCache on the effective
// manifest.
func RuntimeCacheStatusForDisplay(m *manifest.Manifest, key string) RuntimeCacheStatus {
	if m != nil && m.FormatVersion >= manifest.FormatVersionV4 {
		if effective, err := ApplyEnv(m); err == nil {
			m = effective
		}
	}
	return runtimeCacheStatusForManifest(m, key)
}

func runtimeCacheStatusForManifest(m *manifest.Manifest, key string) RuntimeCacheStatus {
	declared := m != nil && m.HasRuntimeCache()
	cap, _ := m.RuntimeCacheCapacityBytes()
	return RuntimeCacheStatusForKey(key, cap, declared)
}

// EnsureRuntimeCache verifies the manifest budget, creates the dedicated
// derived directory, and performs the disk-free admission check. It never
// rejects solely because existing usage exceeds capacity_bytes.
func EnsureRuntimeCache(m *manifest.Manifest, version string) (RuntimeCacheStatus, error) {
	if m == nil || !m.HasRuntimeCache() {
		return RuntimeCacheStatus{}, nil
	}
	capacity, ok := m.RuntimeCacheCapacityBytes()
	if !ok {
		return RuntimeCacheStatus{}, fmt.Errorf("runtime_cache.capacity_bytes must be a positive integer")
	}
	key := RuntimeCacheKey(m, version)
	if key == "" {
		return RuntimeCacheStatus{}, fmt.Errorf("cannot resolve runtime cache key for bundle")
	}
	if !validRuntimeCacheKey(key) {
		return RuntimeCacheStatus{}, fmt.Errorf("invalid runtime cache key: %q", key)
	}
	modelsRoot := paths.Models()
	if err := os.MkdirAll(modelsRoot, 0o755); err != nil {
		return RuntimeCacheStatus{}, err
	}
	resolvedModels, err := filepath.EvalSymlinks(modelsRoot)
	if err != nil {
		return RuntimeCacheStatus{}, err
	}
	root := RuntimeCacheRoot()
	if !safeUnder(modelsRoot, root) {
		return RuntimeCacheStatus{}, fmt.Errorf("runtime cache root escapes models directory: %s", root)
	}
	if info, err := os.Lstat(root); err == nil {
		if isLinkLike(root, info.Mode()) {
			return RuntimeCacheStatus{}, fmt.Errorf("runtime cache root must not be a symlink/junction: %s", root)
		}
		if !info.IsDir() {
			return RuntimeCacheStatus{}, fmt.Errorf("runtime cache root is not a directory: %s", root)
		}
	} else if os.IsNotExist(err) {
		if err := os.Mkdir(root, 0o755); err != nil {
			return RuntimeCacheStatus{}, err
		}
	} else {
		return RuntimeCacheStatus{}, err
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil || !safeUnder(resolvedModels, resolvedRoot) || resolvedRoot == resolvedModels {
		return RuntimeCacheStatus{}, fmt.Errorf("runtime cache root escapes models directory: %s", root)
	}
	dir := root
	for _, part := range strings.Split(key, "/") {
		dir = filepath.Join(dir, part)
		info, lerr := os.Lstat(dir)
		switch {
		case os.IsNotExist(lerr):
			if err := os.Mkdir(dir, 0o755); err != nil {
				return RuntimeCacheStatus{}, err
			}
		case lerr != nil:
			return RuntimeCacheStatus{}, lerr
		case isLinkLike(dir, info.Mode()):
			return RuntimeCacheStatus{}, fmt.Errorf("runtime cache directory must not be a symlink/junction: %s", dir)
		case !info.IsDir():
			return RuntimeCacheStatus{}, fmt.Errorf("runtime cache path is not a directory: %s", dir)
		}
	}
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil || !safeUnder(resolvedRoot, resolvedDir) {
		return RuntimeCacheStatus{}, fmt.Errorf("runtime cache directory escapes root: %s", dir)
	}

	status := RuntimeCacheStatusForKey(key, capacity, true)
	needed := capacity - status.Bytes
	if needed < 0 {
		needed = 0
	}
	if needed > 0 {
		free, err := runtimeCacheDiskFree(dir)
		if err == nil && needed > free {
			return status, fmt.Errorf("not enough disk space for runtime cache in %s: require %s, %s free (free space or point FLASHCLI_HOME at another disk)",
				dir, progress.FormatBytes(needed), progress.FormatBytes(free))
		}
	}
	return status, nil
}

// RuntimeCacheEnv returns the host-injected env entries for a cache status.
func RuntimeCacheEnv(status RuntimeCacheStatus) map[string]string {
	if !status.Declared || status.Path == "" {
		return nil
	}
	out := map[string]string{
		"FLASHCLI_CACHE_DIR": status.Path,
	}
	if status.CapacityBytes > 0 {
		out["FLASHCLI_CACHE_CAPACITY_BYTES"] = strconv.FormatInt(status.CapacityBytes, 10)
	}
	return out
}

// ExpandRuntimeCacheEnv replaces {cache_dir} placeholders in an env map.
func ExpandRuntimeCacheEnv(env map[string]string, status RuntimeCacheStatus) {
	if status.Path == "" || env == nil {
		return
	}
	for k, v := range env {
		if v != "" {
			env[k] = strings.ReplaceAll(v, "{cache_dir}", status.Path)
		}
	}
}

// RuntimeCachePathsForRef returns existing derived cache directories owned by ref.
func RuntimeCachePathsForRef(refArg string) []string {
	refArg = strings.TrimSpace(refArg)
	if refArg == "" {
		return nil
	}
	markers := Markers()
	targets, _ := splitMarkers(markers, refArg)
	seen := map[string]bool{}
	var out []string
	addKey := func(key string) {
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		if dir := runtimeCacheContainedPath(key); dir != "" {
			out = append(out, dir)
		}
	}
	for _, marker := range targets {
		addKey(stringValue(marker["cache_key"]))
	}
	if len(out) == 0 {
		if key, ok := canonicalCacheKey(refArg); ok {
			addKey(key)
		}
	}
	return out
}

// RuntimeCachePaths returns the shared derived-cache root when it exists and
// is a real directory.
func RuntimeCachePaths() []string {
	if _, _, ok := runtimeCacheRootResolved(); !ok {
		return nil
	}
	return []string{RuntimeCacheRoot()}
}

// RemoveRuntimeCache removes the derived cache for ref (or all derived caches
// when all is true) and returns the freed bytes.
func RemoveRuntimeCache(refArg string, all bool) (int64, []string, error) {
	var paths []string
	if all {
		paths = RuntimeCachePaths()
	} else {
		paths = RuntimeCachePathsForRef(refArg)
	}
	if len(paths) == 0 {
		return 0, nil, nil
	}
	freed, err := RemovePaths(paths)
	InvalidateCaches()
	return freed, paths, err
}

// PathBytes returns the recursive file size for one existing cache path.
func PathBytes(path string) int64 {
	return dirSize(path)
}

// RuntimeCacheSize returns the total size of the derived cache root.
func RuntimeCacheSize() int64 {
	if _, _, ok := runtimeCacheRootResolved(); !ok {
		return 0
	}
	return dirSize(RuntimeCacheRoot())
}

func runtimeCacheStatusForMarker(m *manifest.Manifest, key string) RuntimeCacheStatus {
	if m == nil {
		m = &manifest.Manifest{}
	}
	declared := m.HasRuntimeCache()
	cap, _ := m.RuntimeCacheCapacityBytes()
	return RuntimeCacheStatusForKey(key, cap, declared)
}

func markerRuntimeCacheStatus(marker map[string]any, bundleRoot string) RuntimeCacheStatus {
	key := stringValue(marker["cache_key"])
	if key == "" {
		return RuntimeCacheStatus{}
	}
	var m *manifest.Manifest
	if bundleRootUsable(bundleRoot) {
		m, _ = manifest.Load(bundleRoot)
	}
	// Reuse the runtime cell recorded when the bundle was prepared instead of
	// re-probing the host GPU once per cached bundle row.
	if m != nil && m.FormatVersion >= manifest.FormatVersionV4 {
		if envKey := stringValue(marker["env_key"]); envKey != "" {
			if effective, err := m.ApplyEnv(envKey); err == nil {
				return runtimeCacheStatusForManifest(effective, key)
			}
		}
	}
	return RuntimeCacheStatusForDisplay(m, key)
}
