// Package modelview builds the flashserver model view (model ids, grouped cached
// refs, alias routing) from the shared host cache rows. The CLI does not import
// it: model identity is a flashserver concept.
package modelview

import (
	"sort"
	"strconv"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelref"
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
	// Requested is the external model id as it was originally requested: the
	// versionless namespace/model, or the pinned namespace/model:version. It is
	// display-only help for resync; requests must still use a model id.
	Requested string `json:"requested,omitempty"`
	// VersionPinned reports whether Requested carries an explicit version.
	VersionPinned bool `json:"version_pinned,omitempty"`
	// Marker is the raw bundle marker, kept for identity/request-form derivation.
	Marker map[string]any `json:"-"`
	// Refs lists every cached bundle ref that maps to this external model id.
	// A FlashHub model can have several published bundle repos (and the local
	// cache can hold a previous and a current one); the list shows one row per
	// model id and keeps the rest here for readiness and cleanup.
	Refs []string `json:"-"`
	// RefStates maps each cached ref of this model id to its asset readiness.
	// The daemon answers readiness for refs that are cached but not displayed.
	RefStates                 map[string]bool `json:"-"`
	CacheKey                  string          `json:"cache_key"`
	Variant                   string          `json:"variant,omitempty"`
	BundleCached              bool            `json:"bundle_cached"`
	WeightsCached             bool            `json:"weights_cached"`
	Serve                     bool            `json:"serve"`
	Capabilities              []string        `json:"capabilities"`
	BundleBytes               int64           `json:"bundle_bytes"`
	RuntimeID                 string          `json:"runtime_id,omitempty"`
	RuntimeBytes              int64           `json:"runtime_bytes"`
	WeightsBytes              int64           `json:"weights_bytes"`
	WeightsKey                string          `json:"weights_key,omitempty"`
	Directory                 string          `json:"directory"`
	WeightsSource             string          `json:"weights_source,omitempty"`
	WeightsRepo               string          `json:"weights_repo,omitempty"`
	WeightsRev                string          `json:"weights_revision,omitempty"`
	RuntimeCacheBytes         int64           `json:"runtime_cache_bytes"`
	RuntimeCacheCapacityBytes int64           `json:"runtime_cache_capacity_bytes,omitempty"`
	RuntimeCacheOverCapacity  bool            `json:"runtime_cache_over_capacity,omitempty"`
}

// ListModels returns locally cached models keyed by the normalized external
// identity (namespace/model:version). A model can have several cached refs (an
// older publish plus the current one); they are grouped under one row and the
// other refs stay internal for readiness and cleanup.
func ListModels() ([]Model, error) {
	rows, err := host.ListBundleRows()
	if err != nil {
		return nil, err
	}
	return buildModels(modelRows(rows)), nil
}

// ListModelsForDevice is ListModels restricted to one device tag. Legacy markers
// without a tag are accepted as the current device. An empty tag (unavailable
// identity) never exposes another device's tagged markers.
func ListModelsForDevice(deviceTag string) ([]Model, error) {
	rows, err := host.ListBundleRows()
	if err != nil {
		return nil, err
	}
	tag := strings.TrimSpace(deviceTag)
	filtered := make([]host.BundleRow, 0, len(rows))
	for _, row := range rows {
		if row.DeviceTag == "" || (tag != "" && row.DeviceTag == tag) {
			filtered = append(filtered, row)
		}
	}
	return buildModels(modelRows(filtered)), nil
}

func modelRows(rows []host.BundleRow) []Model {
	out := make([]Model, 0, len(rows))
	for _, row := range rows {
		name, version := modelIdentity(row.Marker, row.Ref)
		out = append(out, Model{
			ModelID:                   normalizedModelID(name, version),
			ModelName:                 name,
			ModelVersion:              version,
			DeviceTag:                 row.DeviceTag,
			BundleRef:                 row.Ref,
			Ref:                       row.Ref,
			Marker:                    row.Marker,
			CacheKey:                  row.CacheKey,
			Variant:                   row.Variant,
			BundleCached:              row.BundleCached,
			WeightsCached:             row.WeightsCached,
			Serve:                     row.Serve,
			Capabilities:              row.Capabilities,
			BundleBytes:               row.BundleBytes,
			RuntimeID:                 row.RuntimeID,
			RuntimeBytes:              row.RuntimeBytes,
			WeightsBytes:              row.WeightsBytes,
			WeightsKey:                row.WeightsKey,
			Directory:                 row.Directory,
			WeightsSource:             row.WeightsSource,
			WeightsRepo:               row.WeightsRepo,
			WeightsRev:                row.WeightsRev,
			RuntimeCacheBytes:         row.RuntimeCacheBytes,
			RuntimeCacheCapacityBytes: row.RuntimeCacheCapacityBytes,
			RuntimeCacheOverCapacity:  row.RuntimeCacheOverCapacity,
		})
	}
	return out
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
		best.Requested, best.VersionPinned = requestedForm(best.Marker, key.name, key.version, best.Ref)
		best.Refs = ordered
		best.RefStates = states
		out = append(out, best)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModelID < out[j].ModelID })
	return out
}

// requestedForm returns the external model id as the user originally requested
// it and whether that id pinned a version. The current versionless alias wins
// (it shows where the model id routes now); otherwise the marker's recorded
// requested ids decide, defaulting to the normalized pinned id.
func requestedForm(marker map[string]any, name, version, ref string) (string, bool) {
	name = strings.TrimSpace(name)
	version = strings.TrimSpace(version)
	if name == "" {
		return "", false
	}
	aliasRef := modelref.LookupRefForRequested(modelref.DefaultCachePath(), name)
	if aliasRef == "" && version != "" {
		// No versionless cursor: fall back to the marker's recorded requested
		// ids (legacy markers have no alias entry).
		for _, raw := range host.MarkerModelIDs(marker) {
			if n, v, ok := splitModelID(raw); ok && n == name && v == "" {
				return name, false
			}
		}
	}
	if aliasRef == ref && aliasRef != "" {
		return name, false
	}
	if version == "" {
		return name, true
	}
	return name + ":" + version, true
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
		for _, raw := range host.MarkerModelIDs(marker) {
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

// markerHasModelID reports whether the marker recorded this model id as its
// primary id or as one of its aliases.
func markerHasModelID(marker map[string]any, modelID string) bool {
	if stringValue(marker["model_id"]) == modelID {
		return true
	}
	for _, value := range host.MarkerModelIDs(marker) {
		if value == modelID {
			return true
		}
	}
	return false
}

// PrimaryModelIDForRef returns the normalized external model id recorded for a
// cached bundle ref. It is the offline companion to the alias cache.
func PrimaryModelIDForRef(refStr string) string {
	refStr = strings.TrimSpace(refStr)
	if refStr == "" {
		return ""
	}
	refs, err := host.ListBundleRefs()
	if err != nil {
		return ""
	}
	for _, item := range refs {
		if item.Ref != refStr && item.CacheKey != refStr {
			continue
		}
		name, version := modelIdentity(item.Marker, item.Ref)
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
	// Without a scoped device identity, fail closed instead of serving a
	// marker that may belong to another device.
	if strings.TrimSpace(deviceTag) == "" {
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
	refs, err := host.ListBundleRefs()
	if err != nil {
		return nil
	}
	out := make([]string, 0, 1)
	seen := make(map[string]bool, 1)
	for _, item := range refs {
		markerName, markerVersion := modelIdentity(item.Marker, item.Ref)
		match := markerName == name && (version == "" || markerVersion == version)
		if !match {
			match = markerHasModelID(item.Marker, modelID)
		}
		if seen[item.Ref] || !match {
			continue
		}
		seen[item.Ref] = true
		out = append(out, item.Ref)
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
	refs, err := host.ListBundleRefs()
	if err != nil {
		return nil
	}
	out := make([]string, 0, 1)
	seen := make(map[string]bool, 1)
	for _, item := range refs {
		if item.Ref == "" {
			continue
		}
		if deviceTag != "" && item.DeviceTag != "" && item.DeviceTag != deviceTag {
			continue
		}
		name, version := modelIdentity(item.Marker, item.Ref)
		if name != modelName || version != modelVersion || seen[item.Ref] {
			continue
		}
		seen[item.Ref] = true
		out = append(out, item.Ref)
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

// stringValue is the marker string accessor used by the identity helpers.
func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
