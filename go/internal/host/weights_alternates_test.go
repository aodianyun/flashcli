package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/weights"
)

func writeV4AlternateBundle(t *testing.T) (root, primaryKey, altKey string) {
	t.Helper()
	root = filepath.Join(paths.Bundles(), "demo", "1.0.0")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "demo",
		"defaults": map[string]any{
			"weights": map[string]any{
				"source": "huggingface", "repo": "org/model",
				"revision": "1111111111111111111111111111111111111111",
				"alternates": map[string]any{
					"source": "modelscope", "repo": "ms/model",
					"revision": "3333333333333333333333333333333333333333",
				},
			},
		},
		"environments": map[string]any{
			"linux": map[string]any{"runtime": "runtime/linux"},
		},
	}
	blob, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "flashcli-bundle.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	main, rel, _, err := weights.ManifestSpecs(m, "")
	if err != nil {
		t.Fatal(err)
	}
	cands := main.CandidateSpecs()
	primaryKey = weights.StoreKeyForSpec(m, "", cands[0])
	altKey = weights.StoreKeyForSpec(m, "", cands[1])
	marker, _ := json.Marshal(map[string]any{
		"ref": "flashcli-bundle/demo:1.0.0", "cache_key": "demo/1.0.0",
		"bundle_root": root, "weights_key": primaryKey,
		"weights_keys": []string{primaryKey, altKey},
		"model_name":   "demo", "model_version": "1.0.0",
		"weights_source": "huggingface", "weights_repo": "org/model", "weights_rev": "1111",
	})
	if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	// Write ready alternate-source cache.
	altDir := filepath.Join(paths.Models(), filepath.FromSlash(altKey), filepath.FromSlash(rel))
	if err := os.MkdirAll(altDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "model.safetensors"), []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}
	dl, _ := json.Marshal(map[string]any{
		"source": "modelscope", "repo": "ms/model",
		"revision": "3333333333333333333333333333333333333333",
		"files": []map[string]any{
			{"path": "config.json", "size": 2},
			{"path": "model.safetensors", "size": 7},
		},
	})
	if err := os.WriteFile(filepath.Join(altDir, ".flashcli_download.json"), dl, 0o644); err != nil {
		t.Fatal(err)
	}
	return root, primaryKey, altKey
}

func TestHostFindsAlternateSourceCacheAndCleansIt(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	root, primaryKey, altKey := writeV4AlternateBundle(t)
	_ = root
	rows, err := ListBundleRows()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if !rows[0].WeightsCached || rows[0].WeightsKey != altKey || rows[0].WeightsSource != "modelscope" {
		t.Fatalf("row = %+v, want alternate cache %s (primary %s)", rows[0], altKey, primaryKey)
	}
	if rows[0].WeightsKey == primaryKey {
		t.Fatal("weights key should be the alternate hit key")
	}
	if err := ModelReady("flashcli-bundle/demo:1.0.0"); err != nil {
		t.Fatalf("ModelReady: %v", err)
	}
	altDir := filepath.Join(paths.Models(), filepath.FromSlash(altKey))
	found := false
	for _, p := range RefPaths("flashcli-bundle/demo:1.0.0", true) {
		if p == altDir {
			found = true
		}
	}
	if !found {
		t.Fatalf("RefPaths missing alternate cache dir %s", altDir)
	}
	if _, err := RemoveCachedRef("flashcli-bundle/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(altDir); !os.IsNotExist(err) {
		t.Fatalf("alternate cache dir not removed: %v", err)
	}
}

func TestOrphanPathsUsesRecordedAlternateWeightsKeyWhenRootMissing(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	primaryKey := "store/huggingface/org__model@1111-deadbeef"
	altKey := "store/modelscope/ms__model@3333-cafebabe"
	markerDir := filepath.Join(paths.Bundles(), "demo", "1.0.0")
	if err := os.MkdirAll(markerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref": "flashcli-bundle/demo:1.0.0", "cache_key": "demo/1.0.0",
		"bundle_root":  filepath.Join(t.TempDir(), "gone"),
		"weights_key":  primaryKey,
		"weights_keys": []string{primaryKey, altKey},
	})
	if err := os.WriteFile(filepath.Join(markerDir, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	altDir := filepath.Join(paths.Models(), filepath.FromSlash(altKey))
	if err := os.MkdirAll(altDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "weights.bin"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range OrphanPaths() {
		if p == altDir {
			found = true
		}
	}
	if !found {
		t.Fatalf("OrphanPaths missing recorded alternate cache %s", altDir)
	}
}
