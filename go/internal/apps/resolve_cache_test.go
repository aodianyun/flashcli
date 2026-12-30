package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

func TestResolveCachesPerDevice(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"code":0,"data":{"name":"gemma","version":"1.0.1","organization":{"name":"xym"}}}`)
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	svc := New(t.TempDir())
	svc.DeviceID = func(context.Context) string { return "flc_test_device" }
	first, err := svc.Resolve(context.Background(), "google/gemma:1.0.1")
	if err != nil || first != "xym/gemma:1.0.1" {
		t.Fatalf("first resolve = %q, %v", first, err)
	}
	second, err := svc.Resolve(context.Background(), "google/gemma:1.0.1")
	if err != nil || second != first {
		t.Fatalf("second resolve = %q, %v", second, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("catalog calls = %d, want 1 (cache hit)", got)
	}

	svc.DeviceID = func(context.Context) string { return "flc_other_device" }
	if _, err := svc.Resolve(context.Background(), "google/gemma:1.0.1"); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("catalog calls after device change = %d, want 2", got)
	}
}

func writeAppCachedModel(t *testing.T, key, refStr, modelName, modelVersion, deviceTag string) {
	t.Helper()
	root := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestData := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name":     "app-local-cache-test",
		"defaults": map[string]any{"python_abi": "312"},
		"environments": map[string]any{
			"linux": map[string]any{"runtime": "runtime/linux"},
		},
	}
	manifestBlob, err := json.Marshal(manifestData)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "flashcli-bundle.json"), manifestBlob, 0o644); err != nil {
		t.Fatal(err)
	}
	modelID := modelName + ":" + modelVersion
	marker, err := json.Marshal(map[string]any{
		"ref": refStr, "cache_key": key, "bundle_root": root,
		"weights_key": "store/test/" + key,
		"model_id":    modelID, "model_ids": []string{modelID, modelName},
		"model_name": modelName, "model_version": modelVersion, "device_tag": deviceTag,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".flashcli_bundle.json"), marker, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveUsesLocalCachedMarkerBeforeCatalog(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	const (
		refStr    = "xym/minicpm_v47_1b_rtx:1.0.0"
		modelName = "openbmb/MiniCPM-V-4.7-1B"
		modelVer  = "1.0.0"
		deviceID  = "flc_test_device"
	)
	writeAppCachedModel(
		t, "minicpm_v47_1b_rtx/1.0.0", refStr, modelName, modelVer, modelref.DeviceTag(deviceID),
	)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	svc := New(t.TempDir())
	svc.DeviceID = func(context.Context) string { return deviceID }
	for _, requested := range []string{modelName + ":" + modelVer, modelName} {
		got, err := svc.Resolve(context.Background(), requested)
		if err != nil || got != refStr {
			t.Fatalf("Resolve(%q) = %q, %v; want %q", requested, got, err, refStr)
		}
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("local cache called the catalog %d times", got)
	}

	// Another device's marker is not reused; the catalog miss remains an error.
	svc.DeviceID = func(context.Context) string { return "flc_other_device" }
	if _, err := svc.Resolve(context.Background(), modelName+":"+modelVer); err == nil {
		t.Fatal("other-device resolution must not reuse this device's cached marker")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("other-device catalog calls = %d, want 1", got)
	}
}
