// Package host contains model-agnostic host services shared by the CLI and
// flashserver. It intentionally does not import the CLI presentation layer.
package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/runtime"
	"github.com/aodianyun/flashcli/go/internal/weights"
)

// ModelReady reports whether ref is present in the same local cache view that
// /api/v1/models serves, with a usable bundle and complete weights. Pull calls
// this after preparing so a successful pull guarantees the model is visible;
// callers (CLI pull, flashserver app install) do not need their own readiness
// checks.
func ModelReady(refStr string) error {
	return modelReady(refStr, refStr)
}

// modelReady is ModelReady with a separate display label: readiness matches the
// internal bundle ref, while the error names the external model id when the
// caller has one. Job events and logs must never expose the internal ref.
func modelReady(refStr, label string) error {
	refStr = strings.TrimSpace(refStr)
	if refStr == "" {
		return fmt.Errorf("model ref is required")
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = refStr
	}
	markers, err := readMarkers()
	if err != nil {
		return err
	}
	for _, marker := range markers {
		ref := stringValue(marker["ref"])
		key := stringValue(marker["cache_key"])
		if ref != refStr && key != refStr {
			continue
		}
		root := stringValue(marker["bundle_root"])
		if !bundleRootUsable(root) {
			return fmt.Errorf("model %s is not ready: bundle is missing", label)
		}
		ready, _, _, _, _ := weightsInfoAny(marker, key, root, stringValue(marker["variant"]))
		if !ready {
			return fmt.Errorf("model %s is not ready: weights are incomplete", label)
		}
		return nil
	}
	return fmt.Errorf("model %s is not visible in the local model cache", label)
}

// Area is one cache area for /v1/storage. A rollup area is informational and
// already included in another area; clients must not add it to the total.
type Area struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	Rollup bool   `json:"rollup,omitempty"`
}

// CachedBundle is one synced bundle for the CLI cache view. The CLI operates on
// bundle refs only; model identity is a flashserver concept.
type CachedBundle struct {
	Ref                       string
	BundleCached              bool
	WeightsCached             bool
	BundleBytes               int64
	RuntimeID                 string
	RuntimeBytes              int64
	WeightsBytes              int64
	WeightsKey                string
	RuntimeCacheBytes         int64
	RuntimeCacheCapacityBytes int64
	RuntimeCacheOverCapacity  bool
}

// BundleRef is one cached bundle marker without size/capability probing. It is
// the cheap lookup row for identity/ref queries.
type BundleRef struct {
	Marker     map[string]any
	Ref        string
	CacheKey   string
	Variant    string
	DeviceTag  string
	BundleRoot string
}

// BundleRow is one raw cached-bundle marker for the model view. It carries no
// model identity: modelview derives that from Marker/Ref.
type BundleRow struct {
	Marker                    map[string]any
	Ref                       string
	CacheKey                  string
	Variant                   string
	DeviceTag                 string
	BundleRoot                string
	BundleCached              bool
	WeightsCached             bool
	Serve                     bool
	Capabilities              []string
	BundleBytes               int64
	RuntimeID                 string
	RuntimeBytes              int64
	WeightsBytes              int64
	WeightsKey                string
	Directory                 string
	WeightsSource             string
	WeightsRepo               string
	WeightsRev                string
	RuntimeCacheBytes         int64
	RuntimeCacheCapacityBytes int64
	RuntimeCacheOverCapacity  bool
}

// ListCachedBundles returns one row per cached bundle marker, sorted by bundle
// ref. Rows are physical caches: there is no model-id grouping and no model
// identity is exposed, so a bundle synced by ref is always visible.
func ListCachedBundles() ([]CachedBundle, error) {
	rows, err := ListBundleRows()
	if err != nil {
		return nil, err
	}
	out := make([]CachedBundle, 0, len(rows))
	for _, row := range rows {
		out = append(out, CachedBundle{
			Ref:                       row.Ref,
			BundleCached:              row.BundleCached,
			WeightsCached:             row.WeightsCached,
			BundleBytes:               row.BundleBytes,
			RuntimeID:                 row.RuntimeID,
			RuntimeBytes:              row.RuntimeBytes,
			WeightsBytes:              row.WeightsBytes,
			WeightsKey:                row.WeightsKey,
			RuntimeCacheBytes:         row.RuntimeCacheBytes,
			RuntimeCacheCapacityBytes: row.RuntimeCacheCapacityBytes,
			RuntimeCacheOverCapacity:  row.RuntimeCacheOverCapacity,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out, nil
}

// ListBundleRefs scans every cached bundle marker without probing sizes or
// capabilities. It is the single cache walker for identity/ref lookups.
func ListBundleRefs() ([]BundleRef, error) {
	markers, err := readMarkers()
	if err != nil {
		return nil, err
	}
	out := make([]BundleRef, 0, len(markers))
	for _, marker := range markers {
		key := stringValue(marker["cache_key"])
		if key == "" {
			continue
		}
		ref := stringValue(marker["ref"])
		if ref == "" {
			ref = key
		}
		out = append(out, BundleRef{
			Marker:     marker,
			Ref:        ref,
			CacheKey:   key,
			Variant:    stringValue(marker["variant"]),
			DeviceTag:  stringValue(marker["device_tag"]),
			BundleRoot: stringValue(marker["bundle_root"]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CacheKey < out[j].CacheKey })
	return out, nil
}

// ListBundleRows scans every cached bundle marker with its disk/readiness view.
// It is shared by the CLI ref view and the flashserver model view.
func ListBundleRows() ([]BundleRow, error) {
	refs, err := ListBundleRefs()
	if err != nil {
		return nil, err
	}
	runtimes := readRuntimeIndex()
	out := make([]BundleRow, 0, len(refs))
	for _, item := range refs {
		bundleOK := bundleRootUsable(item.BundleRoot)
		weightsKey := markerWeightsKey(item.Marker, item.CacheKey, item.BundleRoot)
		weightsOK, hitKey, source, repo, rev := weightsInfoAny(item.Marker, item.CacheKey, item.BundleRoot, item.Variant)
		if weightsOK && hitKey != "" {
			weightsKey = hitKey
		}
		runtimeID := markerRuntimeID(item.Marker, runtimes)
		runtimeCache := markerRuntimeCacheStatus(item.Marker, item.BundleRoot)
		out = append(out, BundleRow{
			Marker:                    item.Marker,
			Ref:                       item.Ref,
			CacheKey:                  item.CacheKey,
			Variant:                   item.Variant,
			DeviceTag:                 item.DeviceTag,
			BundleRoot:                item.BundleRoot,
			BundleCached:              bundleOK,
			WeightsCached:             weightsOK,
			Serve:                     bundleOK && bundleServes(item.BundleRoot),
			Capabilities:              bundleServeCapabilities(item.BundleRoot, stringValue(item.Marker["env_key"])),
			BundleBytes:               dirSize(filepath.Join(paths.Bundles(), filepath.FromSlash(item.CacheKey))),
			RuntimeID:                 runtimeID,
			RuntimeBytes:              runtimeSize(runtimeID),
			WeightsBytes:              dirSize(filepath.Join(paths.Models(), filepath.FromSlash(weightsKey))),
			WeightsKey:                weightsKey,
			Directory:                 filepath.ToSlash(filepath.Join(paths.Home(), "{bundles,models}", weightsKey)),
			WeightsSource:             source,
			WeightsRepo:               repo,
			WeightsRev:                rev,
			RuntimeCacheBytes:         runtimeCache.Bytes,
			RuntimeCacheCapacityBytes: runtimeCache.CapacityBytes,
			RuntimeCacheOverCapacity:  runtimeCache.OverCapacity,
		})
	}
	return out, nil
}

// MarkerModelIDs returns the model_ids aliases recorded in a marker.
func MarkerModelIDs(marker map[string]any) []string {
	return modelAliases(marker)
}

func modelAliases(marker map[string]any) []string {
	out := make([]string, 0, 2)
	switch raw := marker["model_ids"].(type) {
	case []any:
		for _, value := range raw {
			if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
	case []string:
		for _, s := range raw {
			if strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// runtimeIndex maps cached bundles back to their per-bundle runtime directory.
// Newer bundle markers already contain runtime_id; the index is a fallback for
// markers written before that field was added.
type runtimeIndex struct {
	byBundleRoot map[string]string
	byRepoURL    map[string]string
}

func readRuntimeIndex() runtimeIndex {
	idx := runtimeIndex{byBundleRoot: map[string]string{}, byRepoURL: map[string]string{}}
	entries, err := os.ReadDir(paths.Runtimes())
	if err != nil {
		return idx
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		marker := runtime.ReadMarker(id)
		if marker == nil {
			continue
		}
		if root := stringValue(marker["bundle_root"]); root != "" {
			idx.byBundleRoot[root] = id
		}
		if repo := stringValue(marker["repo_url"]); repo != "" {
			idx.byRepoURL[repo] = id
		}
	}
	return idx
}

func markerRuntimeID(marker map[string]any, idx runtimeIndex) string {
	if id := stringValue(marker["runtime_id"]); id != "" {
		return id
	}
	if id := idx.byBundleRoot[stringValue(marker["bundle_root"])]; id != "" {
		return id
	}
	if id := idx.byRepoURL[stringValue(marker["repo_url"])]; id != "" {
		return id
	}
	bundleRoot := stringValue(marker["bundle_root"])
	if !bundleRootUsable(bundleRoot) {
		return ""
	}
	m, err := manifest.Load(bundleRoot)
	if err != nil {
		return ""
	}
	if repo := stringValue(marker["repo_url"]); repo != "" {
		return runtime.IDFromRepo(repo, m.Name)
	}
	return runtime.IDFromPath(bundleRoot, m.Name)
}

func runtimeSize(runtimeID string) int64 {
	if runtimeID == "" {
		return 0
	}
	if bytes, ok := cachedRuntimeSizeFor(runtimeID); ok {
		return bytes
	}
	bytes := dirUsage(runtime.Dir(runtimeID), map[fileKey]bool{})
	storeRuntimeSize(runtimeID, bytes)
	return bytes
}

// Storage returns unique allocated disk usage for the local cache areas.
// Hardlinked files are counted once across all areas.
func Storage() []Area {
	items := []struct {
		name string
		path string
	}{
		{"bundles", paths.Bundles()},
		{"models", paths.Models()},
		{"runtimes", paths.Runtimes()},
		{"cache", filepath.Join(paths.Home(), "cache")},
		{"tools", filepath.Join(paths.Home(), "tools")},
		{"python", filepath.Join(paths.Home(), "python")},
	}
	bytes := map[string]int64{}
	seen := map[fileKey]bool{}
	for _, item := range items {
		bytes[item.name] = dirUsage(item.path, seen)
	}
	cacheRoot := filepath.Join(paths.Home(), "cache")
	return []Area{
		{Name: "bundles", Path: filepath.ToSlash(paths.Bundles()), Bytes: bytes["bundles"]},
		{Name: "models", Path: filepath.ToSlash(paths.Models()), Bytes: bytes["models"]},
		{Name: "runtimes", Path: filepath.ToSlash(paths.Runtimes()), Bytes: bytes["runtimes"]},
		{
			Name:  "cache",
			Path:  filepath.ToSlash(cacheRoot),
			Bytes: bytes["cache"] + bytes["tools"] + bytes["python"],
		},
	}
}

// StorageForDevice is Storage plus an informational rollup row for model cache
// entries that are not visible to the current device. The rollup bytes are
// already included in bundles/models/runtimes; clients must not add the row to
// the total.
func StorageForDevice(deviceTag string) []Area {
	areas := Storage()
	areas = append(areas, Area{
		Name:   "stale_models",
		Path:   filepath.ToSlash(filepath.Join(paths.Home(), "{bundles,models,runtimes}")),
		Bytes:  staleModelCacheBytes(deviceTag),
		Rollup: true,
	})
	areas = append(areas, Area{
		Name:   "runtime_cache",
		Path:   filepath.ToSlash(RuntimeCacheRoot()),
		Bytes:  RuntimeCacheSize(),
		Rollup: true,
	})
	return areas
}

// staleModelCacheBytes returns the bytes of cache entries that belong to a
// previous device or are unidentifiable legacy entries, excluding assets still
// referenced by a current marker.
func staleModelCacheBytes(deviceTag string) int64 {
	deviceTag = strings.TrimSpace(deviceTag)
	if deviceTag == "" {
		return 0
	}
	markers, err := readMarkers()
	if err != nil {
		return 0
	}
	runtimes := readRuntimeIndex()
	currentBundle := map[string]bool{}
	currentWeights := map[string]bool{}
	currentRuntime := map[string]bool{}
	currentDerived := map[string]bool{}
	var stale []map[string]any
	for _, marker := range markers {
		if markerIsStale(marker, deviceTag) {
			stale = append(stale, marker)
			continue
		}
		key := stringValue(marker["cache_key"])
		if key != "" {
			currentBundle[key] = true
			currentDerived[key] = true
		}
		for _, weightsKey := range markerWeightsKeys(marker, key, stringValue(marker["bundle_root"])) {
			currentWeights[weightsKey] = true
		}
		if runtimeID := markerRuntimeID(marker, runtimes); runtimeID != "" {
			currentRuntime[runtimeID] = true
		}
	}
	seenBundle := map[string]bool{}
	seenWeights := map[string]bool{}
	seenRuntime := map[string]bool{}
	seenDerived := map[string]bool{}
	var total int64
	for _, marker := range stale {
		key := stringValue(marker["cache_key"])
		if key != "" && !currentBundle[key] && !seenBundle[key] {
			seenBundle[key] = true
			total += dirSize(filepath.Join(paths.Bundles(), filepath.FromSlash(key)))
		}
		if key != "" && !currentDerived[key] && !seenDerived[key] {
			seenDerived[key] = true
			total += runtimeCacheDirSizeForKey(key)
		}
		for _, weightsKey := range markerWeightsKeys(marker, key, stringValue(marker["bundle_root"])) {
			if weightsKey != "" && !currentWeights[weightsKey] && !seenWeights[weightsKey] {
				seenWeights[weightsKey] = true
				total += dirSize(filepath.Join(paths.Models(), filepath.FromSlash(weightsKey)))
			}
		}
		runtimeID := markerRuntimeID(marker, runtimes)
		if runtimeID != "" && !currentRuntime[runtimeID] && !seenRuntime[runtimeID] {
			seenRuntime[runtimeID] = true
			total += runtimeSize(runtimeID)
		}
	}
	return total
}

// markerIsStale reports whether a marker is outside the current device view or
// is an unidentifiable legacy entry.
func markerIsStale(marker map[string]any, deviceTag string) bool {
	tag := strings.TrimSpace(stringValue(marker["device_tag"]))
	if tag != "" && tag != deviceTag {
		return true
	}
	return strings.TrimSpace(stringValue(marker["model_name"])) == "" &&
		strings.TrimSpace(stringValue(marker["model_id"])) == "" &&
		len(modelAliases(marker)) == 0
}

// CleanStaleModelCache removes cached entries for another device or
// unidentifiable legacy markers. Assets shared with a current marker are kept.
func CleanStaleModelCache(deviceTag string) (int64, error) {
	deviceTag = strings.TrimSpace(deviceTag)
	if deviceTag == "" {
		return 0, nil
	}
	markers, err := readMarkers()
	if err != nil {
		return 0, err
	}
	currentRefs := map[string]bool{}
	var stale []map[string]any
	for _, marker := range markers {
		ref := stringValue(marker["ref"])
		if ref == "" {
			ref = stringValue(marker["cache_key"])
		}
		if markerIsStale(marker, deviceTag) {
			stale = append(stale, marker)
			continue
		}
		if ref != "" {
			currentRefs[ref] = true
		}
	}
	var freed int64
	refs := map[string]bool{}
	for _, marker := range stale {
		ref := stringValue(marker["ref"])
		if ref == "" {
			ref = stringValue(marker["cache_key"])
		}
		if ref == "" {
			continue
		}
		if currentRefs[ref] {
			// The ref is still current; only the stale device marker is removed.
			key := stringValue(marker["cache_key"])
			if key != "" {
				_ = os.Remove(filepath.Join(paths.Bundles(), filepath.FromSlash(key), flashhub.MarkerName))
			}
			continue
		}
		if refs[ref] {
			continue
		}
		refs[ref] = true
		res, err := removeCachedRef(ref, false)
		if err != nil {
			if errors.Is(err, ErrNotCached) {
				continue
			}
			return freed, err
		}
		freed += res.FreedBytes
	}
	return freed, nil
}

func readMarkers() ([]map[string]any, error) {
	root := paths.Bundles()
	var out []map[string]any
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() || d.Name() != flashhub.MarkerName {
			return nil
		}
		blob, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var marker map[string]any
		if json.Unmarshal(blob, &marker) != nil {
			return nil
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err == nil {
			marker["cache_key"] = filepath.ToSlash(rel)
		}
		out = append(out, marker)
		return nil
	})
	return out, err
}

func bundleRootUsable(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return false
	}
	_, err = manifest.Load(root)
	return err == nil
}

// BundleRootUsable reports whether root contains a loadable bundle manifest.
func BundleRootUsable(root string) bool {
	return bundleRootUsable(root)
}

// MarkerWeightsKey resolves the shared source/repo@revision store key for a
// cached bundle marker.
func MarkerWeightsKey(marker map[string]any, fallback, bundleRoot string) string {
	return markerWeightsKey(marker, fallback, bundleRoot)
}

func bundleServeCapabilities(root, envKey string) []string {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	cacheKey := root
	if envKey != "" {
		cacheKey = root + "\x00" + envKey
	}
	if caps, ok := cachedCapabilitiesFor(cacheKey); ok {
		return caps
	}
	var caps []string
	if bundleServes(root) {
		if m, err := manifest.Load(root); err == nil {
			var env *manifest.Manifest
			if m.FormatVersion >= manifest.FormatVersionV4 && envKey != "" {
				if applied, aerr := m.ApplyEnv(envKey); aerr == nil {
					env = applied
				}
			}
			if env == nil {
				env, _ = ApplyEnv(m)
			}
			if env != nil {
				caps = env.ServeCapabilities()
			}
		}
	}
	storeCapabilities(cacheKey, caps)
	return caps
}

// bundleServes reports whether the bundle declares a serve entry, either at the
// top level or in one of its environment variants.
func bundleServes(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	blob, err := os.ReadFile(filepath.Join(root, flashhub.ManifestPath))
	if err != nil {
		return false
	}
	var doc struct {
		Entry    map[string]json.RawMessage `json:"entry"`
		Defaults struct {
			Entry map[string]json.RawMessage `json:"entry"`
		} `json:"defaults"`
		Environments map[string]struct {
			Entry map[string]json.RawMessage `json:"entry"`
		} `json:"environments"`
	}
	if json.Unmarshal(blob, &doc) != nil {
		return false
	}
	if _, ok := doc.Entry["serve"]; ok {
		return true
	}
	if _, ok := doc.Defaults.Entry["serve"]; ok {
		return true
	}
	for _, env := range doc.Environments {
		if _, ok := env.Entry["serve"]; ok {
			return true
		}
	}
	return false
}

func markerWeightsKey(marker map[string]any, fallback, bundleRoot string) string {
	keys := markerWeightsKeys(marker, fallback, bundleRoot)
	if len(keys) > 0 {
		return keys[0]
	}
	return ""
}

// markerWeightsKeys returns every store key a marker may own: the recorded
// weights_key (legacy/v3) plus each source-specific key declared by the v4
// manifest (primary + optional alternate).
func markerWeightsKeys(marker map[string]any, fallback, bundleRoot string) []string {
	out := make([]string, 0, 3)
	seen := map[string]bool{}
	add := func(key string) {
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, key)
	}
	if key := stringValue(marker["weights_key"]); key != "" {
		add(key)
	}
	switch raw := marker["weights_keys"].(type) {
	case []any:
		for _, value := range raw {
			if s, ok := value.(string); ok {
				add(s)
			}
		}
	case []string:
		for _, s := range raw {
			add(s)
		}
	}
	if bundleRootUsable(bundleRoot) {
		if m, err := manifest.Load(bundleRoot); err == nil && m.FormatVersion >= 4 {
			if main, _, _, err := weights.ManifestSpecs(m, stringValue(marker["variant"])); err == nil {
				for _, c := range main.CandidateSpecs() {
					add(weights.StoreKeyForSpec(m, "", c))
				}
			} else {
				add(weights.StoreKeyFor(m, ""))
			}
		}
	}
	if len(out) == 0 && fallback != "" {
		add(fallback)
	}
	return out
}

func weightsInfoAny(marker map[string]any, fallback, bundleRoot, variant string) (bool, string, string, string, string) {
	key := markerWeightsKey(marker, fallback, bundleRoot)
	if !bundleRootUsable(bundleRoot) {
		return false, key, "", "", ""
	}
	m, err := manifest.Load(bundleRoot)
	if err != nil {
		return false, key, "", "", ""
	}
	cached, hitKey, source, repo, rev := weightsInfoForManifest(m, key, variant)
	return cached, hitKey, source, repo, rev
}

// WeightsInfo reports whether a bundle's weights are ready in any declared
// source cache and returns the hit source/repo/revision. Both the CLI and
// flashserver use this function so cache readiness cannot diverge.
func WeightsInfo(m *manifest.Manifest, weightsKey, variant string) (bool, string, string, string) {
	if m == nil {
		return false, "", "", ""
	}
	cached, _, source, repo, rev := weightsInfoForManifest(m, weightsKey, variant)
	return cached, source, repo, rev
}

// weightsInfoForManifest scans all declared v4 source caches (local-first);
// v3 keeps the single cache key path.
func weightsInfoForManifest(m *manifest.Manifest, weightsKey, variant string) (bool, string, string, string, string) {
	spec, rel, _, err := weights.ManifestSpecs(m, variant)
	if err != nil {
		if variant == "" {
			return markerCached(filepath.Join(paths.Models(), filepath.FromSlash(weightsKey), "checkpoint")), weightsKey, "", "", ""
		}
		return false, weightsKey, "", "", ""
	}
	if rel == "" && m.FormatVersion < 4 {
		rel = "checkpoint"
	}
	if m.FormatVersion >= 4 {
		candidates := spec.CandidateSpecs()
		primary := candidates[0]
		primaryKey := weights.StoreKeyForSpec(m, "", primary)
		ordered := candidates
		if o, orderErr := weights.OrderedCandidates(spec); orderErr == nil {
			ordered = o
		}
		for _, c := range ordered {
			key := weights.StoreKeyForSpec(m, "", c)
			dir := filepath.Join(paths.Models(), filepath.FromSlash(key), filepath.FromSlash(rel))
			if weights.IsCached(dir, c) {
				return true, key, c.Source, c.Repo, c.Revision
			}
		}
		return false, primaryKey, primary.Source, primary.Repo, primary.Revision
	}
	dir := filepath.Join(paths.Models(), filepath.FromSlash(weightsKey), filepath.FromSlash(rel))
	if weights.IsCached(dir, spec) {
		return true, weightsKey, spec.Source, spec.Repo, spec.Revision
	}
	return false, weightsKey, spec.Source, spec.Repo, spec.Revision
}

// WeightsCachedForMarker reports weights readiness for a cached bundle marker.
func WeightsCachedForMarker(marker map[string]any, fallbackKey string) bool {
	key := stringValue(marker["cache_key"])
	if key == "" {
		key = fallbackKey
	}
	bundleRoot := stringValue(marker["bundle_root"])
	cached, _, _, _, _ := weightsInfoAny(marker, key, bundleRoot, stringValue(marker["variant"]))
	return cached
}

func markerCached(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".flashcli_download.incomplete")); err == nil {
		return false
	}
	cp, ok := weights.ReadMarker(dir)
	if !ok {
		return false
	}
	info, err := os.Stat(cp)
	return err == nil && info.IsDir()
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

type fileKey struct {
	dev uint64
	ino uint64
}

// dirUsage sums allocated bytes while counting each inode only once. Hardlinked
// files (uv cache <-> runtimes) would otherwise be double-counted across areas.
func dirUsage(root string, seen map[fileKey]bool) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if key, ok := fileKeyFor(info); ok {
			if seen[key] {
				return nil
			}
			seen[key] = true
		}
		total += allocatedBytes(info)
		return nil
	})
	return total
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
