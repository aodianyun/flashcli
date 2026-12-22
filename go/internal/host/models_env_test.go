package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

func stubHostGPU(t *testing.T) *int {
	t.Helper()
	old := detectHostGPU
	calls := 0
	detectHostGPU = func() *preflight.GpuInfo {
		calls++
		return nil
	}
	t.Cleanup(func() { detectHostGPU = old })
	return &calls
}

func setupEnvListingTest(t *testing.T) *int {
	t.Helper()
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	InvalidateCaches()
	t.Cleanup(InvalidateCaches)
	return stubHostGPU(t)
}

func writeEnvListingBundle(t *testing.T, name, version, markerEnvKey string) string {
	t.Helper()
	cacheKey := name + "/" + version
	root := filepath.Join(paths.Bundles(), filepath.FromSlash(cacheKey))
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": name,
		"defaults": map[string]any{
			"runtime_cache": map[string]any{"capacity_bytes": 100},
			"entry": map[string]any{
				"serve": map[string]any{
					"module": "serve", "attr": "ServeEngine",
					"capabilities": []any{"openai.chat"},
				},
			},
		},
		"environments": map[string]any{
			"linux": map[string]any{
				"runtime":       "runtime/linux",
				"runtime_cache": map[string]any{"capacity_bytes": 200},
				"entry": map[string]any{
					"serve": map[string]any{"capabilities": []any{"openai.chat", "openai.responses"}},
				},
			},
			"windows": map[string]any{
				"runtime":       "runtime/windows",
				"runtime_cache": map[string]any{"capacity_bytes": 300},
				"entry": map[string]any{
					"serve": map[string]any{"capabilities": []any{"openai.chat", "anthropic.messages"}},
				},
			},
		},
	}
	blob, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, flashhub.ManifestPath), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	marker := map[string]any{
		"ref": "flashcli-bundle/" + name + ":" + version, "cache_key": cacheKey, "bundle_root": root,
		"weights_key": cacheKey, "model_name": name, "model_version": version,
	}
	if markerEnvKey != "" {
		marker["env_key"] = markerEnvKey
	}
	blob, err = json.Marshal(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestListBundleRowsResolvesCurrentRuntimeCellOnce(t *testing.T) {
	calls := setupEnvListingTest(t)
	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "linux")
	for i, markerEnv := range []string{"windows", "not-an-env", ""} {
		writeEnvListingBundle(t, "envdemo-"+string(rune('a'+i)), "1.0.0", markerEnv)
	}
	rows, err := ListBundleRows()
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	wantCaps := []string{"openai.chat", "openai.responses"}
	for _, row := range rows {
		if row.RuntimeCacheCapacityBytes != 200 {
			t.Errorf("%s runtime-cache capacity = %d, want current linux overlay 200", row.Ref, row.RuntimeCacheCapacityBytes)
		}
		if !reflect.DeepEqual(row.Capabilities, wantCaps) {
			t.Errorf("%s capabilities = %v, want current linux overlay %v", row.Ref, row.Capabilities, wantCaps)
		}
	}
	if *calls != 1 {
		t.Fatalf("host GPU probe called %d times for %d cached v4 bundles, want once per listing", *calls, len(rows))
	}
}

func TestListBundleRowsCapabilitiesCacheTracksCurrentRuntimeCell(t *testing.T) {
	calls := setupEnvListingTest(t)
	writeEnvListingBundle(t, "envdemo", "1.0.0", "linux")

	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "linux")
	rows, err := ListBundleRows()
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	wantLinux := []string{"openai.chat", "openai.responses"}
	if rows[0].RuntimeCacheCapacityBytes != 200 || !reflect.DeepEqual(rows[0].Capabilities, wantLinux) {
		t.Fatalf("linux row=%+v", rows[0])
	}

	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "windows")
	rows, err = ListBundleRows()
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	wantWindows := []string{"openai.chat", "anthropic.messages"}
	if rows[0].RuntimeCacheCapacityBytes != 300 || !reflect.DeepEqual(rows[0].Capabilities, wantWindows) {
		t.Fatalf("windows row=%+v", rows[0])
	}
	if *calls != 2 {
		t.Fatalf("host GPU probe called %d times for two listings, want one probe per listing", *calls)
	}
}

func TestListBundleRowsIgnoresRecordedEnvWhenCurrentSelectionFails(t *testing.T) {
	setupEnvListingTest(t)
	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "no-such-runtime")
	writeEnvListingBundle(t, "envdemo", "1.0.0", "windows")

	rows, err := ListBundleRows()
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	// Runtime-cache display falls back to the un-applied manifest defaults.
	if rows[0].RuntimeCacheCapacityBytes != 100 {
		t.Fatalf("capacity followed recorded marker env instead of current selection failure: %+v", rows[0])
	}
	if len(rows[0].Capabilities) != 0 {
		t.Fatalf("capabilities followed recorded marker env instead of current selection failure: %+v", rows[0])
	}
}
