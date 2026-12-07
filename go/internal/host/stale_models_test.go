package host

import (
	"os"
	"path/filepath"
	"testing"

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
