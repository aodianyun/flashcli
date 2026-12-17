package host

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// makeDirLink creates a directory link without requiring Developer Mode on
// Windows: try a real symlink first, then fall back to an NTFS junction.
func makeDirLink(t *testing.T, target, link string) {
	t.Helper()
	symErr := os.Symlink(target, link)
	if symErr == nil {
		return
	}
	if runtime.GOOS != "windows" {
		t.Fatalf("symlink unsupported: %v", symErr)
	}
	out, jerr := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if jerr != nil {
		t.Fatalf("neither symlink nor junction supported: %v; mklink: %s", jerr, strings.TrimSpace(string(out)))
	}
}

func runtimeCacheTestManifest(t *testing.T, capacity float64) *manifest.Manifest {
	t.Helper()
	root := filepath.Join(t.TempDir(), "demo", "1.0.0")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return &manifest.Manifest{
		FormatVersion: 4,
		Name:          "demo",
		Root:          root,
		Raw: map[string]any{
			"runtime_cache": map[string]any{"capacity_bytes": capacity},
		},
	}
}

func TestRuntimeCacheEnsureAndEnv(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	m := runtimeCacheTestManifest(t, 4096)
	st, err := EnsureRuntimeCache(m, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Declared || st.Key != "demo/1.0.0" || st.Path != RuntimeCacheDirForKey("demo/1.0.0") {
		t.Fatalf("status=%+v", st)
	}
	if info, err := os.Stat(st.Path); err != nil || !info.IsDir() {
		t.Fatalf("cache dir not created: %v %v", info, err)
	}
	env := RuntimeCacheEnv(st)
	if env["FLASHCLI_CACHE_DIR"] != st.Path || env["FLASHCLI_CACHE_CAPACITY_BYTES"] != "4096" {
		t.Fatalf("env=%v", env)
	}
	vars := map[string]string{"A": "{cache_dir}/sub"}
	ExpandRuntimeCacheEnv(vars, st)
	if vars["A"] != st.Path+"/sub" {
		t.Fatalf("expanded=%v", vars)
	}
}

func TestRuntimeCacheAbsentIsNoop(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	m := &manifest.Manifest{FormatVersion: 4, Name: "demo", Root: filepath.Join(t.TempDir(), "demo", "1.0.0"), Raw: map[string]any{}}
	st, err := EnsureRuntimeCache(m, "1.0.0")
	if err != nil || st.Declared || st.Path != "" {
		t.Fatalf("status=%+v err=%v", st, err)
	}
	if _, err := os.Stat(RuntimeCacheRoot()); !os.IsNotExist(err) {
		t.Fatalf("derived root should not be created without declaration: %v", err)
	}
}

func TestRuntimeCacheAdmissionAndOverCapacityWarning(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	old := runtimeCacheDiskFree
	defer func() { runtimeCacheDiskFree = old }()
	runtimeCacheDiskFree = func(string) (int64, error) { return 100, nil }
	m := runtimeCacheTestManifest(t, 4096)
	if _, err := EnsureRuntimeCache(m, "1.0.0"); err == nil || !strings.Contains(err.Error(), "not enough disk space") {
		t.Fatalf("expected disk-space admission error, got %v", err)
	}
	runtimeCacheDiskFree = func(string) (int64, error) { return 0, nil }
	if _, err := EnsureRuntimeCache(m, "1.0.0"); err == nil || !strings.Contains(err.Error(), "not enough disk space") {
		t.Fatalf("expected zero-free admission error, got %v", err)
	}

	// Existing usage over declared capacity is warning-only, never an error.
	dir := RuntimeCacheDir(m, "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.bin"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	runtimeCacheDiskFree = func(string) (int64, error) { return 1, nil }
	st, err := EnsureRuntimeCache(m, "1.0.0")
	if err != nil {
		t.Fatalf("over capacity must not fail admission: %v", err)
	}
	if !st.OverCapacity || st.Bytes != 8192 || st.CapacityBytes != 4096 {
		t.Fatalf("status=%+v", st)
	}
}

func TestRuntimeCacheRejectsSymlink(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	m := runtimeCacheTestManifest(t, 4096)
	key := RuntimeCacheKey(m, "1.0.0")
	if err := os.MkdirAll(filepath.Dir(RuntimeCacheDirForKey(key)), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	makeDirLink(t, outside, RuntimeCacheDirForKey(key))
	if _, err := EnsureRuntimeCache(m, "1.0.0"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}
	if st := RuntimeCacheStatusForKey(key, 4096, true); st.Bytes != 0 || st.OverCapacity {
		t.Fatalf("symlink target must not be counted: %+v", st)
	}
}

func TestRuntimeCacheRejectsIntermediateSymlinkAndBadKeys(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	if got := RuntimeCacheDirForKey("../escape"); got != "" {
		t.Fatalf("traversal key accepted: %q", got)
	}
	if got := RuntimeCacheDirForKey("/abs"); got != "" {
		t.Fatalf("absolute key accepted: %q", got)
	}
	if got := RuntimeCacheDirForKey("a//b"); got != "" {
		t.Fatalf("empty segment key accepted: %q", got)
	}
	for _, bad := range []string{`a\b`, `C:\abs`, "a:b"} {
		if got := RuntimeCacheDirForKey(bad); got != "" {
			t.Fatalf("bad key %q accepted: %q", bad, got)
		}
	}
	m := runtimeCacheTestManifest(t, 4096)
	derived := RuntimeCacheRoot()
	if err := os.MkdirAll(derived, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	makeDirLink(t, outside, filepath.Join(derived, "demo"))
	if _, err := EnsureRuntimeCache(m, "1.0.0"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected intermediate symlink rejection, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "1.0.0", "big.bin"), make([]byte, 128), 0o644); err != nil {
		if err := os.MkdirAll(filepath.Join(outside, "1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, "1.0.0", "big.bin"), make([]byte, 128), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if st := RuntimeCacheStatusForKey("demo/1.0.0", 64, true); st.Bytes != 0 || st.OverCapacity {
		t.Fatalf("escaped symlink size counted: %+v", st)
	}
	if paths := RuntimeCachePathsForRef("flashcli-bundle/demo:1.0.0"); len(paths) != 0 {
		t.Fatalf("unsafe cache path returned for cleanup: %v", paths)
	}
}

func writeRuntimeCacheBundle(t *testing.T, capacity float64) (root string, m *manifest.Manifest, ref string) {
	t.Helper()
	ref = "flashcli-bundle/demo:1.0.0"
	root = filepath.Join(paths.Bundles(), "demo", "1.0.0")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "demo",
		"defaults": map[string]any{
			"runtime_cache": map[string]any{"capacity_bytes": capacity},
		},
		"environments": map[string]any{"linux": map[string]any{"runtime": "runtime/linux"}},
	}
	blob, _ := json.Marshal(data)
	if err := os.WriteFile(filepath.Join(root, "flashcli-bundle.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref": ref, "cache_key": "demo/1.0.0", "bundle_root": root,
		"weights_key": "demo/1.0.0", "model_name": "demo", "model_version": "1.0.0",
	})
	if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, m, ref
}

func TestRuntimeCacheHostStatsCleanupAndRefPaths(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	root, m, ref := writeRuntimeCacheBundle(t, 100)
	dir := RuntimeCacheDir(m, "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cache.bin"), make([]byte, 150), 0o644); err != nil {
		t.Fatal(err)
	}

	rows, err := ListBundleRows()
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	row := rows[0]
	if row.RuntimeCacheBytes != 150 || row.RuntimeCacheCapacityBytes != 100 || !row.RuntimeCacheOverCapacity {
		t.Fatalf("row=%+v", row)
	}
	paths := RefPaths(ref, true)
	found := false
	for _, p := range paths {
		if p == dir {
			found = true
		}
	}
	if !found {
		t.Fatalf("RefPaths missing derived dir %s: %v", dir, paths)
	}
	// Shared cache clean must not remove model derived cache.
	if _, err := CleanSharedCachesForDevice([]string{"cache"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("shared cache clean removed runtime cache: %v", err)
	}
	areas := StorageForDevice("")
	foundArea := false
	for _, a := range areas {
		if a.Name == "runtime_cache" && a.Rollup && a.Bytes == 150 {
			foundArea = true
		}
	}
	if !foundArea {
		t.Fatalf("runtime_cache storage rollup missing: %+v", areas)
	}
	freed, removed, err := RemoveRuntimeCache(ref, false)
	if err != nil || len(removed) != 1 || freed <= 0 {
		t.Fatalf("RemoveRuntimeCache freed=%d removed=%v err=%v", freed, removed, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("derived dir still exists: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("targeted runtime-cache clean must keep bundle root: %v", err)
	}
}

func TestOrphanPathsIncludesDerivedAndRemoveCachedRefCleansAll(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	root, m, ref := writeRuntimeCacheBundle(t, 100)
	dir := RuntimeCacheDir(m, "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cache.bin"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveCachedRef(ref); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("RemoveCachedRef must remove derived cache: %v", err)
	}

	// Orphan marker with missing bundle root still points at derived root.
	staleRoot := filepath.Join(paths.Bundles(), "stale", "1.0.0")
	if err := os.MkdirAll(staleRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref": "flashcli-bundle/stale:1.0.0", "cache_key": "stale/1.0.0",
		"bundle_root": filepath.Join(t.TempDir(), "gone"),
	})
	if err := os.WriteFile(filepath.Join(staleRoot, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	staleDerived := RuntimeCacheDirForKey("stale/1.0.0")
	if err := os.MkdirAll(staleDerived, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDerived, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range OrphanPaths() {
		if p == staleDerived {
			found = true
		}
	}
	if !found {
		t.Fatalf("OrphanPaths missing derived dir %s", staleDerived)
	}

	// A derived directory with no marker at all is still an orphan.
	ghost := RuntimeCacheDirForKey("ghost/1.0.0")
	if err := os.MkdirAll(ghost, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ghost, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	found = false
	for _, p := range OrphanPaths() {
		if p == ghost {
			found = true
		}
	}
	if !found {
		t.Fatalf("OrphanPaths missing untracked derived dir %s", ghost)
	}
	_ = root
}

func TestSharedCacheCleanPreservesStaleDerivedCache(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	root, m, _ := writeRuntimeCacheBundle(t, 100)
	// Mark the cached bundle as belonging to another device, then clean the
	// shared cache for the current device.
	markerPath := filepath.Join(root, flashhub.MarkerName)
	var marker map[string]any
	blob, _ := os.ReadFile(markerPath)
	if err := json.Unmarshal(blob, &marker); err != nil {
		t.Fatal(err)
	}
	marker["device_tag"] = "old-device"
	blob, _ = json.Marshal(marker)
	if err := os.WriteFile(markerPath, blob, 0o644); err != nil {
		t.Fatal(err)
	}
	dir := RuntimeCacheDir(m, "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cache.bin"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := CleanSharedCachesForDevice([]string{"cache"}, "current-device"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("stale bundle should be removed by shared cache clean: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("shared cache clean must preserve derived cache: %v", err)
	}
	// The leftover derived directory is now an orphan and can be removed by
	// orphan cleanup.
	found := false
	for _, p := range OrphanPaths() {
		if p == dir {
			found = true
		}
	}
	if !found {
		t.Fatalf("orphan cleanup missing leftover derived cache %s", dir)
	}
}

func TestRuntimeCacheOverlayDisplayAndGlobalRemoval(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "linux")
	root, _, ref := writeRuntimeCacheBundle(t, 100)
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "demo",
		"defaults": map[string]any{
			"runtime_cache": map[string]any{"capacity_bytes": 100},
		},
		"environments": map[string]any{
			"linux": map[string]any{
				"runtime":       "runtime/linux",
				"runtime_cache": map[string]any{"capacity_bytes": 200},
			},
		},
	}
	blob, _ := json.Marshal(data)
	if err := os.WriteFile(filepath.Join(root, "flashcli-bundle.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	dir := RuntimeCacheDirForKey("demo/1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cache.bin"), make([]byte, 250), 0o644); err != nil {
		t.Fatal(err)
	}
	rows, err := ListBundleRows()
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	if rows[0].RuntimeCacheCapacityBytes != 200 || !rows[0].RuntimeCacheOverCapacity {
		t.Fatalf("overlay capacity not reflected: %+v", rows[0])
	}
	freed, removed, err := RemoveRuntimeCache("", true)
	if err != nil || len(removed) == 0 || freed <= 0 {
		t.Fatalf("RemoveRuntimeCache all freed=%d removed=%v err=%v", freed, removed, err)
	}
	if _, err := os.Stat(RuntimeCacheRoot()); !os.IsNotExist(err) {
		t.Fatalf("derived root still exists: %v", err)
	}
	_ = ref
}

func TestResolveWeightsInjectsAndExpandsCacheEnv(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "demo", "1.0.0")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	ckpt := t.TempDir()
	m := &manifest.Manifest{
		FormatVersion: 4,
		Name:          "demo",
		Root:          root,
		Raw: map[string]any{
			"runtime_cache": map[string]any{"capacity_bytes": float64(4096)},
			"env":           map[string]any{"MY_CACHE": "{cache_dir}/sub"},
		},
	}
	_, _, env, err := ResolveWeights(context.Background(), m, root, "1.0.0", "", true, ckpt)
	if err != nil {
		t.Fatal(err)
	}
	dir := RuntimeCacheDir(m, "1.0.0")
	if env["FLASHCLI_CACHE_DIR"] != dir || env["FLASHCLI_CACHE_CAPACITY_BYTES"] != "4096" {
		t.Fatalf("env=%v dir=%s", env, dir)
	}
	if env["MY_CACHE"] != dir+"/sub" {
		t.Fatalf("manifest placeholder not expanded: %q", env["MY_CACHE"])
	}
}
