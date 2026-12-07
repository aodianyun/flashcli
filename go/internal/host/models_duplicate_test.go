package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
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

	blob, err := os.ReadFile(filepath.Join(dir, flashhub.MarkerName))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(blob, &got); err != nil {
		t.Fatal(err)
	}
	if got["model_id"] != "model/B:1.0.0" {
		t.Fatalf("primary model_id = %v", got["model_id"])
	}
	raw, _ := got["model_ids"].([]any)
	want := []any{"model/A", "model/A:1.0.0", "model/B", "model/B:1.0.0"}
	if len(raw) != len(want) {
		t.Fatalf("model_ids = %v, want %v", raw, want)
	}
	for i := range want {
		if raw[i] != want[i] {
			t.Fatalf("model_ids = %v, want %v", raw, want)
		}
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
