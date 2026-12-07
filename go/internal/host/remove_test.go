package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/runtime"
)

func refVersion(r string) string {
	if i := strings.LastIndex(r, ":"); i >= 0 && i < len(r)-1 {
		return r[i+1:]
	}
	return ""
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

func writeTestMarker(t *testing.T, key, ref, weightsKey string) string {
	t.Helper()
	dir := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := ref
	version := refVersion(ref)
	if i := strings.LastIndex(name, ":"); i > 0 {
		name = name[:i]
	}
	marker := map[string]any{
		"ref":           ref,
		"cache_key":     key,
		"bundle_root":   dir,
		"weights_key":   weightsKey,
		"model_name":    name,
		"model_version": version,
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

func TestRemoveCachedRef(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	bundleDir := writeTestMarker(t, "demo/1", "demo:1", "demo/1")
	weightsDir := filepath.Join(paths.Models(), "demo", "1")
	if err := os.MkdirAll(weightsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(weightsDir, "weights.bin"), []byte("weights-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := RemoveCachedRef("demo:1")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Removed || res.FreedBytes <= 0 {
		t.Fatalf("res = %+v", res)
	}
	if _, err := os.Stat(bundleDir); !os.IsNotExist(err) {
		t.Fatalf("bundle dir still exists: %v", err)
	}
	if _, err := os.Stat(weightsDir); !os.IsNotExist(err) {
		t.Fatalf("weights dir still exists: %v", err)
	}
	if _, err := RemoveCachedRef("demo:1"); err == nil {
		t.Fatal("expected missing-ref error")
	}
}

func TestRemoveCachedRefKeepsSharedWeights(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	firstBundle := writeTestMarker(t, "demo/1", "demo:1", "shared/weights")
	writeTestMarker(t, "demo/2", "demo:2", "shared/weights")
	weightsDir := filepath.Join(paths.Models(), "shared", "weights")
	if err := os.MkdirAll(weightsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(weightsDir, "weights.bin"), []byte("weights-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := RemoveCachedRef("demo:1")
	if err != nil {
		t.Fatal(err)
	}
	if !res.SharedWeights {
		t.Fatalf("expected shared weights, got %+v", res)
	}
	if _, err := os.Stat(firstBundle); !os.IsNotExist(err) {
		t.Fatalf("bundle dir still exists: %v", err)
	}
	if _, err := os.Stat(weightsDir); err != nil {
		t.Fatalf("shared weights removed: %v", err)
	}

	if _, err := RemoveCachedRef("demo:2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(weightsDir); !os.IsNotExist(err) {
		t.Fatalf("weights dir still exists: %v", err)
	}
}

func TestRemoveCachedRefRemovesRuntime(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	bundleDir := writeTestMarker(t, "demo/1", "demo:1", "demo/1")
	runtimeID := "demo-1-runtime"
	if err := runtime.WriteMarker(runtimeID, map[string]any{"bundle_root": bundleDir}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtime.Dir(runtimeID), "torch.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	rewriteMarker(t, bundleDir, map[string]any{"runtime_id": runtimeID})

	res, err := RemoveCachedRef("demo:1")
	if err != nil {
		t.Fatal(err)
	}
	if res.FreedBytes < 4096 {
		t.Fatalf("freed_bytes = %d, want >= 4096", res.FreedBytes)
	}
	if _, err := os.Stat(runtime.Dir(runtimeID)); !os.IsNotExist(err) {
		t.Fatalf("runtime dir still exists: %v", err)
	}
}

func TestRemoveCachedRefMatchesCanonicalCacheKey(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	bundleDir := writeTestMarker(t, "demo/1.0.0", "", "demo/1.0.0")
	weightsDir := filepath.Join(paths.Models(), "demo", "1.0.0")
	if err := os.MkdirAll(weightsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(weightsDir, "weights.bin"), []byte("weights-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := RemoveCachedRef("flashcli-bundle/demo:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Removed {
		t.Fatalf("res = %+v", res)
	}
	if _, err := os.Stat(bundleDir); !os.IsNotExist(err) {
		t.Fatalf("bundle dir still exists: %v", err)
	}
	if _, err := os.Stat(weightsDir); !os.IsNotExist(err) {
		t.Fatalf("weights dir still exists: %v", err)
	}
}
