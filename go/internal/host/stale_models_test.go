package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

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

// writeUpgradeManifest makes a cached bundle complete so it is ready without a
// network pull after an upgrade.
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

func storageArea(areas []Area, name string) (Area, bool) {
	for _, area := range areas {
		if area.Name == name {
			return area, true
		}
	}
	return Area{}, false
}

// A cache entry from another device is not listed for this device but is shown
// as its own informational row, and the cache-clean API removes it.
func TestStorageForDeviceRollsUpStaleModels(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	currentDir := writeTestMarker(t, "cur/1", "cur/model:1.0.0", "shared/1")
	rewriteMarker(t, currentDir, map[string]any{"device_tag": "dev"})
	oldDir := writeTestMarker(t, "old/1", "old/model:1.0.0", "old/1")
	rewriteMarker(t, oldDir, map[string]any{"device_tag": "other"})
	writeStorageWeights(t, "shared/1")
	writeStorageWeights(t, "old/1")

	areas := StorageForDevice("dev")
	stale, ok := storageArea(areas, "stale_models")
	if !ok {
		t.Fatal("missing stale_models area")
	}
	if !stale.Rollup || stale.Bytes <= 0 {
		t.Fatalf("stale area = %+v, want a positive rollup", stale)
	}

	freed, err := CleanStaleModelCache("dev")
	if err != nil {
		t.Fatal(err)
	}
	if freed <= 0 {
		t.Fatalf("freed = %d", freed)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("old device bundle still present: %v", err)
	}
	if _, err := os.Stat(currentDir); err != nil {
		t.Fatalf("current bundle removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Models(), "old", "1")); !os.IsNotExist(err) {
		t.Fatalf("old weights still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Models(), "shared", "1", "weights.bin")); err != nil {
		t.Fatalf("shared weights removed: %v", err)
	}
	if after, _ := storageArea(StorageForDevice("dev"), "stale_models"); after.Bytes != 0 {
		t.Fatalf("stale bytes after clean = %d, want 0", after.Bytes)
	}
}

// The `cache` target also removes old-device model data, so cleaning the
// shared cache cannot leave hidden model caches behind.
func TestCleanSharedCachesRemovesStaleModels(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	writeStorageFixture(t, home)
	oldDir := writeTestMarker(t, "old/1", "old/model:1.0.0", "old/1")
	rewriteMarker(t, oldDir, map[string]any{"device_tag": "other"})
	writeStorageWeights(t, "old/1")

	if _, err := CleanSharedCachesForDevice([]string{"cache"}, "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("old device bundle still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Models(), "old", "1")); !os.IsNotExist(err) {
		t.Fatalf("old weights still present: %v", err)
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
	if stale, ok := storageArea(StorageForDevice("dev"), "stale_models"); !ok || stale.Bytes <= 0 {
		t.Fatalf("stale area = %+v ok=%v", stale, ok)
	}
	if _, err := CleanStaleModelCache("dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatalf("legacy bundle still present: %v", err)
	}
}
