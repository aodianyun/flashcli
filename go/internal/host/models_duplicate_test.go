package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// writeModelMarker creates one cached bundle marker for tests.
func writeModelMarker(t *testing.T, key, ref, modelID string) {
	t.Helper()
	dir := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := map[string]any{
		"ref":      ref,
		"model_id": modelID,
	}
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

	refs := ModelRefs(model)
	if !reflect.DeepEqual(refs, wantRefs) {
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
			Ref:        "xym/qwen3_asr_17b_rtx:1.0.1",
			ResolvedAt: time.Now().UTC(),
		},
		"new": {
			Requested: model, ModelName: model, Version: "1.0.1",
			Ref:        "asr/qwen3_asr:1.0.1",
			ResolvedAt: time.Now().UTC().Add(-time.Hour),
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

func TestRecordModelIDKeepsEveryAlias(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	const key = "a__one/1.0.0"
	const ref = "a/one:1.0.0"
	dir := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{"ref": ref, "cache_key": key, "bundle_root": dir})
	if err := os.WriteFile(filepath.Join(dir, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := recordModelID(dir, ref, "model/A", "model/A", "1.0.0", "dev"); err != nil {
		t.Fatal(err)
	}
	if err := recordModelID(dir, ref, "model/B", "model/B", "1.0.0", "dev"); err != nil {
		t.Fatal(err)
	}
	for _, modelID := range []string{"model/A", "model/B"} {
		if refs := ModelRefs(modelID); !reflect.DeepEqual(refs, []string{ref}) {
			t.Fatalf("ModelRefs(%q) = %v", modelID, refs)
		}
	}
	models, err := ListModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ModelID != "model/B:1.0.0" {
		t.Fatalf("models = %+v, active id should be the latest", models)
	}
}

// The CLI cache view lists physical bundles by ref, including bundles synced by
// ref that have no model identity. It never groups by model id.
func TestListCachedBundlesByRef(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	writeModelMarker(t, "demo/1.0.0", "flashcli-bundle/demo:1.0.0", "")
	writeModelMarker(t, "inkling_2_mini/1.0.0", "flashrt/inkling_2_mini:1.0.0", "thinkingmachines/Inkling-2-Mini")

	bundles, err := ListCachedBundles()
	if err != nil {
		t.Fatal(err)
	}
	if len(bundles) != 2 {
		t.Fatalf("bundles = %+v, want one row per cached ref", bundles)
	}
	want := []string{"flashcli-bundle/demo:1.0.0", "flashrt/inkling_2_mini:1.0.0"}
	for i, ref := range want {
		if bundles[i].Ref != ref {
			t.Fatalf("bundles[%d] = %q, want %q (rows must be ref-sorted)", i, bundles[i].Ref, ref)
		}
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
