package modelview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/runtime"
)

// writeModelMarker creates one cached bundle marker for tests.
func writeModelMarker(t *testing.T, key, ref, modelID string) {
	t.Helper()
	dir := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := map[string]any{"ref": ref, "model_id": modelID}
	blob, err := json.Marshal(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, flashhub.MarkerName), blob, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeAliasCache(t *testing.T, entries map[string]modelref.CacheEntry) {
	t.Helper()
	path := modelref.DefaultCachePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	blob, err := json.Marshal(modelref.CacheFile{Version: 1, Models: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, blob, 0o644); err != nil {
		t.Fatal(err)
	}
}

func rewriteMarker(t *testing.T, bundleDir string, edit map[string]any) {
	t.Helper()
	path := filepath.Join(bundleDir, flashhub.MarkerName)
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var marker map[string]any
	if err := json.Unmarshal(blob, &marker); err != nil {
		t.Fatal(err)
	}
	for key, value := range edit {
		marker[key] = value
	}
	blob, err = json.Marshal(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, blob, 0o644); err != nil {
		t.Fatal(err)
	}
}

func refVersion(r string) string {
	if i := strings.LastIndex(r, ":"); i >= 0 && i < len(r)-1 {
		return r[i+1:]
	}
	return ""
}

func writeTestMarker(t *testing.T, key, ref, weightsKey string) string {
	t.Helper()
	dir := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := ref
	if i := strings.LastIndex(name, ":"); i > 0 {
		name = name[:i]
	}
	marker := map[string]any{
		"ref":           ref,
		"cache_key":     key,
		"bundle_root":   dir,
		"weights_key":   weightsKey,
		"model_name":    name,
		"model_version": refVersion(ref),
	}
	blob, err := json.Marshal(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, flashhub.MarkerName), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "payload.bin"), []byte("bundle-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeUpgradeManifest(t *testing.T, dir string) {
	t.Helper()
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "one",
		"defaults": map[string]any{
			"python_abi": "312",
			"entry":      map[string]any{"run": map[string]any{"kind": "python", "module": "run", "attr": "RunEngine"}},
		},
		"environments": map[string]any{"sm89-cu124-linux-x86_64-py312": map[string]any{"runtime": "runtime/x"}},
	}
	blob, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "flashcli-bundle.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeStorageWeights(t *testing.T, key string) {
	t.Helper()
	dir := filepath.Join(paths.Models(), filepath.FromSlash(key))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "weights.bin"), make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
}

func storageArea(areas []host.Area, name string) (host.Area, bool) {
	for _, area := range areas {
		if area.Name == name {
			return area, true
		}
	}
	return host.Area{}, false
}

func TestListModelsRequestedForm(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	ref := "flashrt/model:1.0.0"
	writeModelMarker(t, "model/1.0.0", ref, "ns/model:1.0.0")
	writeAliasCache(t, map[string]modelref.CacheEntry{
		"k": {Requested: "ns/model", ModelName: "ns/model", Version: "1.0.0", Ref: ref},
	})
	models, err := ListModels()
	if err != nil || len(models) != 1 {
		t.Fatalf("models = %+v err=%v", models, err)
	}
	if models[0].Requested != "ns/model" || models[0].VersionPinned {
		t.Fatalf("versionless row = %+v", models[0])
	}
}

func TestListModelsPinnedRequestedForm(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	writeModelMarker(t, "model/1.0.0", "flashrt/model:1.0.0", "ns/model:1.0.0")
	models, err := ListModels()
	if err != nil || len(models) != 1 {
		t.Fatalf("models = %+v err=%v", models, err)
	}
	if models[0].Requested != "ns/model:1.0.0" || !models[0].VersionPinned {
		t.Fatalf("pinned row = %+v", models[0])
	}
}

func TestListModelsPinnedWhenAliasPointsElsewhere(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	writeModelMarker(t, "model/1.0.0", "flashrt/model:1.0.0", "ns/model:1.0.0")
	writeModelMarker(t, "model/1.0.2", "flashrt/model:1.0.2", "ns/model:1.0.2")
	// The versionless cursor still points at 1.0.0; the 1.0.2 row was pinned.
	writeAliasCache(t, map[string]modelref.CacheEntry{
		"k": {Requested: "ns/model", ModelName: "ns/model", Version: "1.0.0", Ref: "flashrt/model:1.0.0"},
	})
	models, err := ListModels()
	if err != nil || len(models) != 2 {
		t.Fatalf("models = %+v err=%v", models, err)
	}
	byID := map[string]Model{}
	for _, m := range models {
		byID[m.ModelID] = m
	}
	if row := byID["ns/model:1.0.0"]; row.Requested != "ns/model" || row.VersionPinned {
		t.Fatalf("cursor row = %+v", row)
	}
	if row := byID["ns/model:1.0.2"]; row.Requested != "ns/model:1.0.2" || !row.VersionPinned {
		t.Fatalf("newer row = %+v", row)
	}
}

func TestModelCapabilitiesJSONDistinguishesEmpty(t *testing.T) {
	blob, err := json.Marshal(Model{Capabilities: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(blob, &fields); err != nil {
		t.Fatal(err)
	}
	if got := string(fields["capabilities"]); got != "[]" {
		t.Fatalf("empty capabilities JSON = %s, want []", got)
	}
	blob, err = json.Marshal(Model{})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(blob, &fields); err != nil {
		t.Fatal(err)
	}
	if got := string(fields["capabilities"]); got != "null" {
		t.Fatalf("nil capabilities JSON = %s, want null", got)
	}
}

// One model version can be served by several published bundle repos. The local
// cache may hold an older publish next to the current one; the external model
// list must expose exactly one row per (model, version).
func TestListModelsDedupesSameVersionRefs(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	const model = "Qwen/Qwen3-ASR-1.7B"
	writeModelMarker(t, "xym__qwen3_asr_17b_rtx/1.0.1", "xym/qwen3_asr_17b_rtx:1.0.1", model)
	writeModelMarker(t, "asr__qwen3_asr/1.0.1", "asr/qwen3_asr:1.0.1", model)

	models, err := ListModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("models = %+v, want one row per model+version", models)
	}
	got := models[0]
	if got.ModelID != model+":1.0.1" {
		t.Fatalf("model id = %q, want %q", got.ModelID, model+":1.0.1")
	}
	if got.BundleRef != "asr/qwen3_asr:1.0.1" {
		t.Fatalf("bundle_ref = %q", got.BundleRef)
	}
	wantRefs := []string{"asr/qwen3_asr:1.0.1", "xym/qwen3_asr_17b_rtx:1.0.1"}
	if !reflect.DeepEqual(got.Refs, wantRefs) {
		t.Fatalf("refs = %v, want %v", got.Refs, wantRefs)
	}
	if refs := ModelRefs(model); !reflect.DeepEqual(refs, wantRefs) {
		t.Fatalf("ModelRefs = %v, want %v", refs, wantRefs)
	}
}

// The displayed bundle ref follows the alias cache, because that is the ref a
// request with this model id routes to.
func TestListModelsPrefersTheAliasedRef(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	const model = "Qwen/Qwen3-ASR-1.7B"
	writeModelMarker(t, "xym__qwen3_asr_17b_rtx/1.0.1", "xym/qwen3_asr_17b_rtx:1.0.1", model)
	writeModelMarker(t, "asr__qwen3_asr/1.0.1", "asr/qwen3_asr:1.0.1", model)
	writeAliasCache(t, map[string]modelref.CacheEntry{
		"old": {
			Requested: model, ModelName: model, Version: "1.0.1",
			Ref: "xym/qwen3_asr_17b_rtx:1.0.1", ResolvedAt: time.Now().UTC(),
		},
		"new": {
			Requested: model, ModelName: model, Version: "1.0.1",
			Ref: "asr/qwen3_asr:1.0.1", ResolvedAt: time.Now().UTC().Add(-time.Hour),
		},
	})

	models, err := ListModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].BundleRef != "xym/qwen3_asr_17b_rtx:1.0.1" {
		t.Fatalf("models = %+v, want the aliased ref", models)
	}
}

func TestModelRefsVersionedAndVersionless(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	const model = "Qwen/Qwen3-ASR-1.7B"
	writeModelMarker(t, "asr__qwen3_asr/1.0.1", "asr/qwen3_asr:1.0.1", model)
	writeModelMarker(t, "asr__qwen3_asr/1.0.3", "asr/qwen3_asr:1.0.3", model)

	all := ModelRefs(model)
	if !reflect.DeepEqual(all, []string{"asr/qwen3_asr:1.0.1", "asr/qwen3_asr:1.0.3"}) {
		t.Fatalf("versionless refs = %v", all)
	}
	one := ModelRefs(model + ":1.0.1")
	if !reflect.DeepEqual(one, []string{"asr/qwen3_asr:1.0.1"}) {
		t.Fatalf("versioned refs = %v", one)
	}
}

func TestListModelsReportsRuntimePerBundle(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	bundleDir := writeTestMarker(t, "demo/1", "demo:1", "demo/1")
	weightsDir := filepath.Join(paths.Models(), "demo", "1")
	if err := os.MkdirAll(weightsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(weightsDir, "weights.bin"), []byte("weights-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	runtimeID := "demo-1-runtime"
	if err := runtime.WriteMarker(runtimeID, map[string]any{"runtime_id": runtimeID, "bundle_root": bundleDir}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtime.Dir(runtimeID), "torch.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	rewriteMarker(t, bundleDir, map[string]any{"runtime_id": runtimeID})

	models, err := ListModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("models = %+v", models)
	}
	got := models[0]
	if got.RuntimeID != runtimeID {
		t.Fatalf("runtime_id = %q, want %q", got.RuntimeID, runtimeID)
	}
	if got.RuntimeBytes < 4096 {
		t.Fatalf("runtime_bytes = %d, want >= 4096", got.RuntimeBytes)
	}
	if got.BundleBytes <= 0 || got.WeightsBytes <= 0 {
		t.Fatalf("bundle/weights bytes = %d/%d", got.BundleBytes, got.WeightsBytes)
	}
}

func TestListModelsFindsRuntimeByBundleRoot(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	bundleDir := writeTestMarker(t, "legacy/1", "legacy:1", "legacy/1")
	runtimeID := "legacy-1-runtime"
	if err := runtime.WriteMarker(runtimeID, map[string]any{"bundle_root": bundleDir}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtime.Dir(runtimeID), "torch.bin"), make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	models, err := ListModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].RuntimeID != runtimeID || models[0].RuntimeBytes < 2048 {
		t.Fatalf("models = %+v", models)
	}
}

func TestPickLocalModelVersionedAndVersionless(t *testing.T) {
	models := []Model{
		{ModelName: "model/one", ModelVersion: "1.0.1", Ref: "asr/one:1.0.1", BundleCached: true, WeightsCached: true},
		{ModelName: "model/one", ModelVersion: "1.0.3", Ref: "asr/one:1.0.3", BundleCached: true, WeightsCached: true},
	}
	got, ok := pickLocalModel(models, "model/one")
	if !ok || got.ModelVersion != "1.0.3" || got.Ref != "asr/one:1.0.3" {
		t.Fatalf("versionless = %+v ok=%v", got, ok)
	}
	got, ok = pickLocalModel(models, "model/one:1.0.1")
	if !ok || got.ModelVersion != "1.0.1" || got.Ref != "asr/one:1.0.1" {
		t.Fatalf("versioned = %+v ok=%v", got, ok)
	}
	if _, ok := pickLocalModel(models, "model/one:1.0.2"); ok {
		t.Fatal("missing version must not match")
	}
	notReady := []Model{
		{ModelName: "model/one", ModelVersion: "1.0.1", Ref: "asr/one:1.0.1", BundleCached: true, WeightsCached: true},
		{ModelName: "model/one", ModelVersion: "1.0.3", Ref: "asr/one:1.0.3", BundleCached: true},
	}
	got, ok = pickLocalModel(notReady, "model/one")
	if !ok || got.ModelVersion != "1.0.3" {
		t.Fatalf("versionless must pick the highest cached version: %+v ok=%v", got, ok)
	}
}

func TestLocalModelRequiresScopedDeviceTag(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	dir := writeTestMarker(t, "one/1.0.1", "asr/one:1.0.1", "one/1.0.1")
	writeUpgradeManifest(t, dir)
	rewriteMarker(t, dir, map[string]any{"device_tag": "dev-other"})
	if _, ok := LocalModel("asr/one:1.0.1", "dev-other"); !ok {
		t.Fatal("own device tag should find cached marker")
	}
	if _, ok := LocalModel("asr/one:1.0.1", ""); ok {
		t.Fatal("empty device tag must fail closed rather than reuse a tagged marker")
	}
	if models, err := ListModelsForDevice(""); err != nil || len(models) != 0 {
		t.Fatalf("empty device tag list = %+v, %v; want no tagged markers", models, err)
	}
}

// An upgraded host reuses a complete cache. A legacy marker with no
// model_name/model_version is normalized from its recorded model_id/alias and
// becomes visible without re-downloading the bundle.
func TestUpgradeNormalizesLegacyMarkerWithoutRedownload(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	legacyDir := writeTestMarker(t, "one/1.0.1", "asr/one:1.0.1", "one/1.0.1")
	writeUpgradeManifest(t, legacyDir)
	rewriteMarker(t, legacyDir, map[string]any{"model_name": "", "model_version": ""})
	writeAliasCache(t, map[string]modelref.CacheEntry{
		"legacy": {
			Requested: "model/one:1.0.1", ModelName: "model/one", Version: "1.0.1",
			Ref: "asr/one:1.0.1", ResolvedAt: time.Now().UTC(),
		},
	})
	models, err := ListModelsForDevice("dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ModelID != "model/one:1.0.1" {
		t.Fatalf("models = %+v, want the normalized legacy identity", models)
	}
	if got, ok := LocalModel("model/one", "dev"); !ok || got.Ref != "asr/one:1.0.1" {
		t.Fatalf("local upgrade lookup = %+v ok=%v", got, ok)
	}
}

// A marker that cannot be identified is never shown as a fake model row; it is
// reported in the stale rollup and removed by the cache-clean targets.
func TestUnidentifiableLegacyMarkerIsStale(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	legacyDir := writeTestMarker(t, "legacy/1", "legacy:1", "legacy/1")
	rewriteMarker(t, legacyDir, map[string]any{"model_name": "", "model_version": ""})
	writeStorageWeights(t, "legacy/1")

	models, err := ListModelsForDevice("dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 0 {
		t.Fatalf("models = %+v, want none", models)
	}
	if stale, ok := storageArea(host.StorageForDevice("dev"), "stale_models"); !ok || stale.Bytes <= 0 {
		t.Fatalf("stale area = %+v ok=%v", stale, ok)
	}
	if _, err := host.CleanStaleModelCache("dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatalf("stale bundle still present: %v", err)
	}
}
