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
	"strconv"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/runtime"
	"github.com/aodianyun/flashcli/go/internal/weights"
)

// Model is a locally cached model view for the HTTP API. The external identity
// is ModelID; BundleRef is display-only and Ref is internal.
type Model struct {
	// ModelID is the normalized external FlashHub model id
	// (namespace/model:version).
	ModelID string `json:"model"`
	// ModelName/ModelVersion are the identity components; DeviceTag scopes the
	// local mapping. They are internal-only.
	ModelName    string `json:"-"`
	ModelVersion string `json:"-"`
	DeviceTag    string `json:"-"`
	// BundleRef is the resolved internal bundle ref exposed for display only in
	// the model list. Requests never accept it.
	BundleRef string `json:"bundle_ref,omitempty"`
	// Ref is the internal bundle ref (cache/routing key); never JSON.
	Ref string `json:"-"`
	// Refs lists every cached bundle ref that maps to this external model id.
	// A FlashHub model can have several published bundle repos (and the local
	// cache can hold a previous and a current one); the list shows one row per
	// model id and keeps the rest here for readiness and cleanup.
	Refs []string `json:"-"`
	// RefStates maps each cached ref of this model id to its asset readiness.
	// The daemon answers readiness for refs that are cached but not displayed.
	RefStates     map[string]bool `json:"-"`
	CacheKey      string          `json:"cache_key"`
	Variant       string          `json:"variant,omitempty"`
	BundleCached  bool            `json:"bundle_cached"`
	WeightsCached bool            `json:"weights_cached"`
	Serve         bool            `json:"serve"`
	Capabilities  []string        `json:"capabilities"`
	BundleBytes   int64           `json:"bundle_bytes"`
	RuntimeID     string          `json:"runtime_id,omitempty"`
	RuntimeBytes  int64           `json:"runtime_bytes"`
	WeightsBytes  int64           `json:"weights_bytes"`
	WeightsKey    string          `json:"weights_key,omitempty"`
	Directory     string          `json:"directory"`
	WeightsSource string          `json:"weights_source,omitempty"`
	WeightsRepo   string          `json:"weights_repo,omitempty"`
	WeightsRev    string          `json:"weights_revision,omitempty"`
}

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
		weightsKey := markerWeightsKey(marker, key, root)
		ready, _, _, _ := weightsInfo(weightsKey, root, stringValue(marker["variant"]))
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

// ListModels returns locally cached models keyed by the normalized external
// identity (namespace/model:version). A model can have several cached refs (an
// older publish plus the current one); they are grouped under one row and the
// other refs stay internal for readiness and cleanup.
func ListModels() ([]Model, error) {
	raw, err := listCachedModels()
	if err != nil {
		return nil, err
	}
	return buildModels(raw), nil
}

// CachedBundle is one synced bundle for the CLI cache view. The CLI operates on
// bundle refs only; model identity is a flashserver concept.
type CachedBundle struct {
	Ref           string
	BundleCached  bool
	WeightsCached bool
	BundleBytes   int64
	RuntimeID     string
	RuntimeBytes  int64
	WeightsBytes  int64
	WeightsKey    string
}

// ListCachedBundles returns one row per cached bundle marker, sorted by bundle
// ref. Rows are physical caches: there is no model-id grouping and no model
// identity is exposed, so a bundle synced by ref is always visible.
func ListCachedBundles() ([]CachedBundle, error) {
	rows, err := listCachedModels()
	if err != nil {
		return nil, err
	}
	out := make([]CachedBundle, 0, len(rows))
	for _, m := range rows {
		out = append(out, CachedBundle{
			Ref:           m.Ref,
			BundleCached:  m.BundleCached,
			WeightsCached: m.WeightsCached,
			BundleBytes:   m.BundleBytes,
			RuntimeID:     m.RuntimeID,
			RuntimeBytes:  m.RuntimeBytes,
			WeightsBytes:  m.WeightsBytes,
			WeightsKey:    m.WeightsKey,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out, nil
}

// ListModelsForDevice is ListModels restricted to one device tag. Legacy markers
// without a tag are accepted as the current device.
func ListModelsForDevice(deviceTag string) ([]Model, error) {
	raw, err := listCachedModels()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(deviceTag) == "" {
		return buildModels(raw), nil
	}
	filtered := make([]Model, 0, len(raw))
	for _, m := range raw {
		if m.DeviceTag == "" || m.DeviceTag == deviceTag {
			filtered = append(filtered, m)
		}
	}
	return buildModels(filtered), nil
}

type modelIdentityKey struct {
	name    string
	version string
}

func buildModels(raw []Model) []Model {
	groups := make(map[modelIdentityKey][]Model, len(raw))
	order := make([]modelIdentityKey, 0, len(raw))
	for _, m := range raw {
		if m.ModelName == "" || m.ModelVersion == "" {
			continue
		}
		key := modelIdentityKey{name: m.ModelName, version: m.ModelVersion}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], m)
	}
	out := make([]Model, 0, len(order))
	for _, key := range order {
		candidates := groups[key]
		preferred := modelref.LookupRefForModel(modelref.DefaultCachePath(), key.name, key.version)
		best := pickModel(candidates, preferred)
		refs := make([]string, 0, len(candidates))
		states := make(map[string]bool, len(candidates))
		for _, m := range candidates {
			refs = append(refs, m.Ref)
			states[m.Ref] = modelAssetsReady(m)
		}
		sort.Strings(refs)
		ordered := make([]string, 0, len(refs))
		ordered = append(ordered, best.Ref)
		for _, r := range refs {
			if r != best.Ref {
				ordered = append(ordered, r)
			}
		}
		best.ModelID = normalizedModelID(key.name, key.version)
		best.ModelName = key.name
		best.ModelVersion = key.version
		best.Refs = ordered
		best.RefStates = states
		out = append(out, best)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModelID < out[j].ModelID })
	return out
}

// listCachedModels returns one row per cached bundle marker.
func listCachedModels() ([]Model, error) {
	markers, err := readMarkers()
	if err != nil {
		return nil, err
	}
	runtimes := readRuntimeIndex()
	out := make([]Model, 0, len(markers))
	for _, marker := range markers {
		key := stringValue(marker["cache_key"])
		if key == "" {
			continue
		}
		ref := stringValue(marker["ref"])
		if ref == "" {
			ref = key
		}
		name, version := modelIdentity(marker, ref)
		variant := stringValue(marker["variant"])
		bundleRoot := stringValue(marker["bundle_root"])
		bundleOK := bundleRootUsable(bundleRoot)
		weightsKey := markerWeightsKey(marker, key, bundleRoot)
		weightsOK, source, repo, rev := weightsInfo(weightsKey, bundleRoot, variant)
		runtimeID := markerRuntimeID(marker, runtimes)
		out = append(out, Model{
			ModelID:       normalizedModelID(name, version),
			ModelName:     name,
			ModelVersion:  version,
			DeviceTag:     stringValue(marker["device_tag"]),
			BundleRef:     ref,
			Ref:           ref,
			CacheKey:      key,
			Variant:       variant,
			BundleCached:  bundleOK,
			WeightsCached: weightsOK,
			Serve:         bundleOK && bundleServes(bundleRoot),
			Capabilities:  bundleServeCapabilities(bundleRoot),
			BundleBytes:   dirSize(filepath.Join(paths.Bundles(), filepath.FromSlash(key))),
			RuntimeID:     runtimeID,
			RuntimeBytes:  runtimeSize(runtimeID),
			WeightsBytes:  dirSize(filepath.Join(paths.Models(), filepath.FromSlash(weightsKey))),
			WeightsKey:    weightsKey,
			Directory:     filepath.ToSlash(filepath.Join(paths.Home(), "{bundles,models}", weightsKey)),
			WeightsSource: source,
			WeightsRepo:   repo,
			WeightsRev:    rev,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CacheKey < out[j].CacheKey })
	return out, nil
}

// normalizedModelID joins the external model name and version.
func normalizedModelID(name, version string) string {
	name = strings.Trim(strings.TrimSpace(name), "/")
	version = strings.TrimSpace(version)
	if name == "" || version == "" {
		return ""
	}
	return name + ":" + version
}

// splitModelID splits namespace/model[:version]. A bare namespace/model has an
// empty version; a value without exactly one slash is not a model id.
func splitModelID(raw string) (name, version string, ok bool) {
	ns, model, ver, err := modelref.Split(strings.TrimSpace(raw))
	if err != nil || ns == "" || model == "" {
		return "", "", false
	}
	return ns + "/" + model, ver, true
}

// modelIdentity returns the normalized external identity recorded in a marker.
// New markers store model_name/model_version; legacy markers are derived from
// model_id/model_ids, then from the addressable alias cache, and finally from
// the bundle ref version.
func modelIdentity(marker map[string]any, ref string) (name, version string) {
	name = strings.TrimSpace(stringValue(marker["model_name"]))
	version = strings.TrimSpace(stringValue(marker["model_version"]))
	if name == "" {
		if id := strings.TrimSpace(stringValue(marker["model_id"])); id != "" {
			if n, v, ok := splitModelID(id); ok {
				name = n
				if version == "" {
					version = v
				}
			}
		}
	}
	if name == "" {
		for _, raw := range modelAliases(marker) {
			if n, v, ok := splitModelID(raw); ok {
				name = n
				if version == "" {
					version = v
				}
				break
			}
		}
	}
	if name == "" {
		if requested := modelref.LookupRequested(modelref.DefaultCachePath(), ref); requested != "" {
			if n, v, ok := splitModelID(requested); ok {
				name = n
				if version == "" {
					version = v
				}
			}
		}
	}
	if version == "" {
		version = modelVersion(ref)
	}
	return name, version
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

// PrimaryModelIDForRef returns the normalized external model id recorded for a
// cached bundle ref. It is the offline companion to the alias cache.
func PrimaryModelIDForRef(refStr string) string {
	refStr = strings.TrimSpace(refStr)
	if refStr == "" {
		return ""
	}
	markers, err := readMarkers()
	if err != nil {
		return ""
	}
	for _, marker := range markers {
		ref := stringValue(marker["ref"])
		key := stringValue(marker["cache_key"])
		if ref != refStr && key != refStr {
			continue
		}
		name, version := modelIdentity(marker, ref)
		return normalizedModelID(name, version)
	}
	return ""
}

// LocalModel returns a locally cached model for the requested identity. A
// versioned id must match exactly; a versionless id picks the highest cached
// version. It never touches the network; an incomplete cache is repaired by the
// caller.
func LocalModel(modelID, deviceTag string) (Model, bool) {
	if _, _, ok := splitModelID(modelID); !ok {
		return Model{}, false
	}
	models, err := ListModelsForDevice(deviceTag)
	if err != nil {
		return Model{}, false
	}
	return pickLocalModel(models, modelID)
}

// pickLocalModel selects a cached model from an already filtered list. A
// versioned id must match exactly; a versionless id picks the highest version.
func pickLocalModel(models []Model, modelID string) (Model, bool) {
	name, version, ok := splitModelID(modelID)
	if !ok {
		return Model{}, false
	}
	var best Model
	found := false
	for _, m := range models {
		if m.ModelName != name {
			continue
		}
		if version != "" && m.ModelVersion != version {
			continue
		}
		if !m.BundleCached {
			continue
		}
		if !found || compareModelVersion(m.ModelVersion, best.ModelVersion) > 0 {
			best = m
			found = true
		}
	}
	return best, found
}

// ModelRefs returns every cached bundle ref that maps to modelID. A versionless
// model id matches every cached version of that model; a versioned id matches
// only that version. Aliases recorded in model_ids are matched exactly.
func ModelRefs(modelID string) []string {
	modelID = strings.TrimSpace(modelID)
	name, version, ok := splitModelID(modelID)
	if !ok {
		return nil
	}
	markers, err := readMarkers()
	if err != nil {
		return nil
	}
	out := make([]string, 0, 1)
	seen := make(map[string]bool, 1)
	for _, marker := range markers {
		key := stringValue(marker["cache_key"])
		if key == "" {
			continue
		}
		ref := stringValue(marker["ref"])
		if ref == "" {
			ref = key
		}
		markerName, markerVersion := modelIdentity(marker, ref)
		match := markerName == name && (version == "" || markerVersion == version)
		if !match {
			match = markerHasModelID(marker, modelID)
		}
		if seen[ref] || !match {
			continue
		}
		seen[ref] = true
		out = append(out, ref)
	}
	sort.Strings(out)
	return out
}

// ModelRefsFor returns cached refs for one exact identity on a device. Legacy
// markers without a device tag are accepted; a different non-empty tag is not.
func ModelRefsFor(modelName, modelVersion, deviceTag string) []string {
	modelName = strings.TrimSpace(modelName)
	modelVersion = strings.TrimSpace(modelVersion)
	if modelName == "" || modelVersion == "" {
		return nil
	}
	markers, err := readMarkers()
	if err != nil {
		return nil
	}
	out := make([]string, 0, 1)
	seen := make(map[string]bool, 1)
	for _, marker := range markers {
		ref := stringValue(marker["ref"])
		if ref == "" {
			ref = stringValue(marker["cache_key"])
		}
		if ref == "" {
			continue
		}
		tag := stringValue(marker["device_tag"])
		if deviceTag != "" && tag != "" && tag != deviceTag {
			continue
		}
		name, version := modelIdentity(marker, ref)
		if name != modelName || version != modelVersion || seen[ref] {
			continue
		}
		seen[ref] = true
		out = append(out, ref)
	}
	sort.Strings(out)
	return out
}

// PreferredModelRef returns the cached ref a model id currently routes to,
// falling back to the newest cached ref. It is used by local management
// operations when the FlashHub catalog is unavailable; it never invents a ref.
func PreferredModelRef(modelID string) string {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ""
	}
	name, version, ok := splitModelID(modelID)
	if !ok {
		return ""
	}
	refs := ModelRefs(modelID)
	if len(refs) == 0 {
		return ""
	}
	if ref := modelref.LookupRefForModel(modelref.DefaultCachePath(), name, version); ref != "" && containsString(refs, ref) {
		return ref
	}
	sort.Slice(refs, func(i, j int) bool {
		if c := compareModelVersion(modelVersion(refs[i]), modelVersion(refs[j])); c != 0 {
			return c > 0
		}
		return refs[i] < refs[j]
	})
	return refs[0]
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// pickModel chooses the display row for one model id: the ref the alias cache
// currently routes to, then a complete cache, then the newest bundle version.
func pickModel(candidates []Model, preferred string) Model {
	best := candidates[0]
	for _, m := range candidates[1:] {
		if betterModel(m, best, preferred) {
			best = m
		}
	}
	return best
}

func betterModel(a, b Model, preferred string) bool {
	if (a.Ref == preferred) != (b.Ref == preferred) {
		return a.Ref == preferred
	}
	if ar, br := modelAssetsReady(a), modelAssetsReady(b); ar != br {
		return ar
	}
	if a.BundleCached != b.BundleCached {
		return a.BundleCached
	}
	if a.WeightsCached != b.WeightsCached {
		return a.WeightsCached
	}
	if c := compareModelVersion(modelVersion(a.Ref), modelVersion(b.Ref)); c != 0 {
		return c > 0
	}
	return a.Ref < b.Ref
}

// modelAssetsReady is the shared readiness rule for one cached bundle row.
func modelAssetsReady(m Model) bool {
	return m.BundleCached && m.WeightsCached && (m.RuntimeID == "" || m.RuntimeBytes > 0)
}

// modelVersion returns the bundle version suffix of a ref.
func modelVersion(r string) string {
	if i := strings.LastIndex(r, ":"); i >= 0 && i < len(r)-1 {
		return r[i+1:]
	}
	return ""
}

// compareModelVersion compares numeric version segments; non-numeric segments
// fall back to a string comparison at that position.
func compareModelVersion(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		avs, bvs := versionPart(as, i), versionPart(bs, i)
		av, aerr := strconv.Atoi(avs)
		bv, berr := strconv.Atoi(bvs)
		if aerr == nil && berr == nil {
			if av != bv {
				if av > bv {
					return 1
				}
				return -1
			}
			continue
		}
		if avs != bvs {
			if avs > bvs {
				return 1
			}
			return -1
		}
	}
	return 0
}

func versionPart(parts []string, i int) string {
	if i < len(parts) {
		return parts[i]
	}
	return ""
}

// PublicModelID returns the normalized app-facing model id for a cached model
// row. Fake sources and older caches may leave ModelID empty; fall back to the
// marker identity, the alias cache, and finally the internal ref.
func PublicModelID(m Model) string {
	if id := strings.TrimSpace(m.ModelID); id != "" {
		return id
	}
	if id := PrimaryModelIDForRef(m.Ref); id != "" {
		return id
	}
	if id := modelref.LookupRequested(modelref.DefaultCachePath(), m.Ref); id != "" {
		if name, version, ok := splitModelID(id); ok {
			return normalizedModelID(name, version)
		}
		return id
	}
	return m.Ref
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
	var stale []map[string]any
	for _, marker := range markers {
		if markerIsStale(marker, deviceTag) {
			stale = append(stale, marker)
			continue
		}
		key := stringValue(marker["cache_key"])
		if key != "" {
			currentBundle[key] = true
		}
		if weightsKey := markerWeightsKey(marker, key, stringValue(marker["bundle_root"])); weightsKey != "" {
			currentWeights[weightsKey] = true
		}
		if runtimeID := markerRuntimeID(marker, runtimes); runtimeID != "" {
			currentRuntime[runtimeID] = true
		}
	}
	seenBundle := map[string]bool{}
	seenWeights := map[string]bool{}
	seenRuntime := map[string]bool{}
	var total int64
	for _, marker := range stale {
		key := stringValue(marker["cache_key"])
		if key != "" && !currentBundle[key] && !seenBundle[key] {
			seenBundle[key] = true
			total += dirSize(filepath.Join(paths.Bundles(), filepath.FromSlash(key)))
		}
		weightsKey := markerWeightsKey(marker, key, stringValue(marker["bundle_root"]))
		if weightsKey != "" && !currentWeights[weightsKey] && !seenWeights[weightsKey] {
			seenWeights[weightsKey] = true
			total += dirSize(filepath.Join(paths.Models(), filepath.FromSlash(weightsKey)))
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
	ref := stringValue(marker["ref"])
	if ref == "" {
		ref = stringValue(marker["cache_key"])
	}
	name, _ := modelIdentity(marker, ref)
	return name == ""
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
		res, err := RemoveCachedRef(ref)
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

func bundleServeCapabilities(root string) []string {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	if caps, ok := cachedCapabilitiesFor(root); ok {
		return caps
	}
	var caps []string
	if bundleServes(root) {
		if m, err := manifest.Load(root); err == nil {
			if env, err := ApplyEnv(m); err == nil {
				caps = env.ServeCapabilities()
			}
		}
	}
	storeCapabilities(root, caps)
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
	if key := stringValue(marker["weights_key"]); key != "" {
		return key
	}
	if !bundleRootUsable(bundleRoot) {
		return fallback
	}
	m, err := manifest.Load(bundleRoot)
	if err != nil || m.FormatVersion < 4 {
		return fallback
	}
	return weights.StoreKeyFor(m, "")
}

func weightsInfo(weightsKey, bundleRoot, variant string) (bool, string, string, string) {
	if !bundleRootUsable(bundleRoot) {
		return false, "", "", ""
	}
	m, err := manifest.Load(bundleRoot)
	if err != nil {
		return false, "", "", ""
	}
	return WeightsInfo(m, weightsKey, variant)
}

// WeightsInfo reports whether a bundle's weights are ready in the shared store
// and returns their source/repo/revision. Both the CLI and flashserver use this
// function so cache readiness cannot diverge.
func WeightsInfo(m *manifest.Manifest, weightsKey, variant string) (bool, string, string, string) {
	if m == nil {
		return false, "", "", ""
	}
	spec, rel, _, err := weights.ManifestSpecs(m, variant)
	if err != nil {
		if variant == "" {
			return markerCached(filepath.Join(paths.Models(), filepath.FromSlash(weightsKey), "checkpoint")), "", "", ""
		}
		return false, "", "", ""
	}
	if rel == "" && m.FormatVersion < 4 {
		rel = "checkpoint"
	}
	dir := filepath.Join(paths.Models(), filepath.FromSlash(weightsKey), filepath.FromSlash(rel))
	if weights.IsCached(dir, spec) {
		return true, spec.Source, spec.Repo, spec.Revision
	}
	return false, spec.Source, spec.Repo, spec.Revision
}

// WeightsCachedForMarker reports weights readiness for a cached bundle marker.
func WeightsCachedForMarker(marker map[string]any, fallbackKey string) bool {
	key := stringValue(marker["cache_key"])
	if key == "" {
		key = fallbackKey
	}
	bundleRoot := stringValue(marker["bundle_root"])
	weightsKey := markerWeightsKey(marker, key, bundleRoot)
	cached, _, _, _ := weightsInfo(weightsKey, bundleRoot, stringValue(marker["variant"]))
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
