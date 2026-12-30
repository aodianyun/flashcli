package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

func TestResolveManagementModelPrefersLocalCacheWhenCatalogUnavailable(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	const (
		refStr    = "asr/qwen3_asr:1.0.3"
		modelName = "Qwen/Qwen3-ASR-1.7B"
		modelVer  = "1.0.3"
		deviceID  = "flc_test"
	)
	writeLocalCachedModel(t, "asr__qwen3_asr/1.0.3", refStr, modelName, modelVer, modelref.DeviceTag(deviceID))
	catalog := &resolverCatalog{err: errors.New("FlashHub https://x: dial tcp: timeout")}
	s := &Server{Catalog: catalog, DeviceID: deviceID}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/clean", nil)
	got, fail := s.resolveManagementModel(context.Background(), req, modelName)
	if fail != nil || got.Ref != refStr || got.Source != "cache" {
		t.Fatalf("local management resolve = %+v fail=%+v", got, fail)
	}
	if catalog.calls != 0 {
		t.Fatalf("local management resolve called catalog %d times", catalog.calls)
	}

	// A model with no local marker is a real miss; a catalog 404 still fails.
	catalog.err = errors.New("FlashHub https://x: HTTP 404")
	if _, fail := s.resolveManagementModel(context.Background(), req, "Qwen/Unknown"); fail == nil {
		t.Fatal("404 for an uncached model must not fall back")
	}
}

func writeLocalCachedModel(t *testing.T, key, refStr, modelName, modelVersion, deviceTag string) string {
	t.Helper()
	root := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestData := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name":     "local-cache-test",
		"defaults": map[string]any{"python_abi": "312"},
		"environments": map[string]any{
			"linux": map[string]any{"runtime": "runtime/linux"},
		},
	}
	blob, err := json.Marshal(manifestData)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "flashcli-bundle.json"), blob, 0o644); err != nil {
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
	if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

type resolverCatalog struct {
	calls     int
	err       error
	detail    flashhub.Repository
	list      []flashhub.Repository
	deviceIDs []string
}

func (c *resolverCatalog) ListModels(context.Context, string, string, int, string, int, int) ([]flashhub.Repository, int, int, error) {
	if c.list != nil {
		return c.list, len(c.list), 7, nil
	}
	return nil, 0, 0, nil
}
func (c *resolverCatalog) GetModel(_ context.Context, _, _, _, _, deviceID string) (flashhub.Repository, error) {
	c.calls++
	c.deviceIDs = append(c.deviceIDs, deviceID)
	if c.err != nil {
		return flashhub.Repository{}, c.err
	}
	return c.detail, nil
}

// identityCatalog resolves namespace/name[:version] to the same bundle ref.
// It lets gateway tests use bundle-ish refs while exercising the production
// rule that every external model id goes through the model catalog.
type identityCatalog struct{}

func (identityCatalog) ListModels(context.Context, string, string, int, string, int, int) ([]flashhub.Repository, int, int, error) {
	return nil, 0, 0, nil
}

func (identityCatalog) GetModel(_ context.Context, namespace, model, version, _, _ string) (flashhub.Repository, error) {
	if version == "" {
		version = "1.0.0"
	}
	return flashhub.Repository{
		Name: model, Version: version,
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: namespace},
	}, nil
}

func (identityCatalog) ListTags(context.Context) ([]flashhub.Tag, error) { return nil, nil }
func (identityCatalog) PutDevice(context.Context, string, flashhub.DeviceReport) error {
	return nil
}

func (c *resolverCatalog) ListTags(context.Context) ([]flashhub.Tag, error) { return nil, nil }
func (c *resolverCatalog) PutDevice(context.Context, string, flashhub.DeviceReport) error {
	return nil
}

func TestResolveModelBundleRefAndUpstream(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	catalog := &resolverCatalog{detail: flashhub.Repository{
		Name: "qwen3", Version: "1.0.0",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}}
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}

	// External model ids resolve through the catalog; bundle refs have no
	// pass-through, even when they look like namespace/name:version.
	first, fail := s.resolveModel(context.Background(), "xym/qwen3:1.0.0", "", "")
	if fail != nil || first.Ref != "xym/qwen3:1.0.0" || first.Source != "flashhub" {
		t.Fatalf("first = %+v fail=%+v", first, fail)
	}
	if catalog.calls != 1 {
		t.Fatalf("catalog calls = %d", catalog.calls)
	}
	if len(catalog.deviceIDs) != 1 || catalog.deviceIDs[0] != "flc_test" {
		t.Fatalf("catalog device ids = %v", catalog.deviceIDs)
	}

	got, fail := s.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", "")
	if fail != nil || got.Ref != "xym/qwen3:1.0.0" || got.Requested != "Qwen/Qwen3-8B" || got.Source != "flashhub" {
		t.Fatalf("upstream = %+v fail=%+v", got, fail)
	}
	if catalog.calls != 2 {
		t.Fatalf("catalog calls = %d", catalog.calls)
	}

	cached, fail := s.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", "")
	if fail != nil || cached.Ref != got.Ref || cached.Source != "cache" {
		t.Fatalf("cached = %+v fail=%+v", cached, fail)
	}
	if catalog.calls != 2 {
		t.Fatalf("cache missed: calls=%d", catalog.calls)
	}
}

// A resolved model id shares the namespace/name:version shape with a bundle
// ref. A known alias must win, otherwise the gateway tries to download a
// non-existent FlashHub repository (google/gemma-4-E2B-it:1.0.1 -> HTTP 404).
func TestResolveModelPrefersCachedAliasOverBundleShape(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	catalog := &resolverCatalog{}
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}
	cache := s.aliasCache(s.deviceQueryID(context.Background()))
	cache.Put("google/gemma-4-E2B-it:1.0.1", "", modelCacheEntry{
		Requested: "google/gemma-4-E2B-it:1.0.1",
		Ref:       "xym/gemma4_e2b_it:1.0.1",
		Owner:     "xym",
		Name:      "gemma4_e2b_it",
		Version:   "1.0.1",
	})

	got, fail := s.resolveModel(context.Background(), "google/gemma-4-E2B-it:1.0.1", "", "")
	if fail != nil {
		t.Fatal(fail)
	}
	if got.Ref != "xym/gemma4_e2b_it:1.0.1" || got.Source != "cache" {
		t.Fatalf("resolved = %+v", got)
	}
	if catalog.calls != 0 {
		t.Fatalf("cached alias called the catalog %d times", catalog.calls)
	}

	// A fresh resync of a known alias re-asks the catalog instead of passing
	// the model id through as a (non-existent) bundle repository.
	catalog.detail = flashhub.Repository{
		Name: "gemma4_e2b_it", Version: "1.0.1",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}
	fresh, fail := s.resolveModelWith(context.Background(), "google/gemma-4-E2B-it:1.0.1", "", "", true)
	if fail != nil || fresh.Ref != "xym/gemma4_e2b_it:1.0.1" || fresh.Source != "flashhub" {
		t.Fatalf("fresh = %+v fail=%+v", fresh, fail)
	}
	if catalog.calls != 1 {
		t.Fatalf("fresh resolve calls = %d", catalog.calls)
	}
}

func TestResolveModelErrorsAndStaleCache(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	catalog := &resolverCatalog{detail: flashhub.Repository{
		Name: "qwen3", Version: "1.0.0",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}}
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}
	if _, fail := s.resolveModel(context.Background(), "bad", "", ""); fail == nil || fail.Code != "invalid_model" {
		t.Fatalf("invalid = %+v", fail)
	}
	if _, fail := s.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", ""); fail != nil {
		t.Fatal(fail)
	}

	catalog.err = errors.New("FlashHub https://x: HTTP 500")
	if got, fail := s.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", ""); fail != nil || got.Source != "cache" {
		t.Fatalf("stale fallback = %+v fail=%+v", got, fail)
	}

	catalog.err = errors.New("FlashHub https://x: HTTP 404")
	if _, fail := s.resolveModel(context.Background(), "Qwen/Unknown", "", ""); fail == nil || fail.Status != http.StatusNotFound {
		t.Fatalf("404 = %+v", fail)
	}
}

func TestModelAliasCachePersistsUntilRefresh(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	catalog := &resolverCatalog{detail: flashhub.Repository{
		Name: "qwen3", Version: "1.0.0",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}}
	first := &Server{Catalog: catalog, DeviceID: "flc_test"}
	if got, fail := first.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", ""); fail != nil || got.Ref != "xym/qwen3:1.0.0" {
		t.Fatalf("first resolve = %+v fail=%+v", got, fail)
	}

	// Age the persisted alias: it must still be authoritative across daemon
	// restarts until an explicit refresh.
	blob, err := os.ReadFile(modelCachePath())
	if err != nil {
		t.Fatal(err)
	}
	var file modelCacheFile
	if err := json.Unmarshal(blob, &file); err != nil {
		t.Fatal(err)
	}
	for key, entry := range file.Models {
		entry.ResolvedAt = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		file.Models[key] = entry
	}
	oldBlob, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelCachePath(), oldBlob, 0o644); err != nil {
		t.Fatal(err)
	}

	catalog.detail.Version = "1.0.1"
	second := &Server{Catalog: catalog, DeviceID: "flc_test"}
	cached, fail := second.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", "")
	if fail != nil || cached.Ref != "xym/qwen3:1.0.0" || cached.Source != "cache" {
		t.Fatalf("persisted alias = %+v fail=%+v", cached, fail)
	}
	if catalog.calls != 1 {
		t.Fatalf("persisted alias called catalog: %d", catalog.calls)
	}

	fresh, fail := second.resolveModelWith(context.Background(), "Qwen/Qwen3-8B", "", "", true)
	if fail != nil || fresh.Ref != "xym/qwen3:1.0.1" {
		t.Fatalf("fresh resolve = %+v fail=%+v", fresh, fail)
	}
	if catalog.calls != 2 {
		t.Fatalf("fresh resolve calls = %d", catalog.calls)
	}
}

func TestModelAliasCacheDoesNotStoreDeviceID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	catalog := &resolverCatalog{detail: flashhub.Repository{
		Name: "qwen3", Version: "1.0.0",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}}
	s := &Server{Catalog: catalog, DeviceID: "flc_secret_device"}
	if _, fail := s.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", ""); fail != nil {
		t.Fatal(fail)
	}
	blob, err := os.ReadFile(modelCachePath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), "flc_secret_device") {
		t.Fatalf("alias cache persisted the device id:\n%s", blob)
	}
	if !strings.Contains(string(blob), "device_tag") {
		t.Fatalf("alias cache is missing the invalidation tag:\n%s", blob)
	}
}

func TestModelAliasCacheInvalidatesOnDeviceChange(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	catalog := &resolverCatalog{detail: flashhub.Repository{
		Name: "qwen3", Version: "1.0.0",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}}
	first := &Server{Catalog: catalog, DeviceID: "flc_first"}
	if _, fail := first.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", ""); fail != nil {
		t.Fatal(fail)
	}
	firstBlob, err := os.ReadFile(modelCachePath())
	if err != nil {
		t.Fatal(err)
	}

	second := &Server{Catalog: catalog, DeviceID: "flc_second"}
	if _, fail := second.resolveModel(context.Background(), "Qwen/Qwen3-8B", "", ""); fail != nil {
		t.Fatal(fail)
	}
	if catalog.calls != 2 {
		t.Fatalf("device change did not invalidate the alias cache: calls=%d", catalog.calls)
	}
	secondBlob, err := os.ReadFile(modelCachePath())
	if err != nil {
		t.Fatal(err)
	}
	var firstFile, secondFile modelCacheFile
	if err := json.Unmarshal(firstBlob, &firstFile); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(secondBlob, &secondFile); err != nil {
		t.Fatal(err)
	}
	if firstFile.DeviceTag == "" || firstFile.DeviceTag == secondFile.DeviceTag {
		t.Fatalf("device tag did not change: %q -> %q", firstFile.DeviceTag, secondFile.DeviceTag)
	}
}

func TestResolveManagementModelForms(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	catalog := &resolverCatalog{detail: flashhub.Repository{
		Name: "qwen3", Version: "1.0.0",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}}
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}
	for _, tc := range []struct {
		requested string
		ref       string
		source    string
	}{
		{"xym/qwen3:1.0.0", "xym/qwen3:1.0.0", "flashhub"},
		{"Qwen/Qwen3-8B", "xym/qwen3:1.0.0", "flashhub"},
	} {
		got, fail := s.resolveManagementModel(context.Background(), httptest.NewRequest(http.MethodPost, "/api/v1/models/preload", nil), tc.requested)
		if fail != nil {
			t.Fatalf("%s: %+v", tc.requested, fail)
		}
		if got.Ref != tc.ref || got.Source != tc.source || got.Requested != tc.requested {
			t.Fatalf("%s = %+v", tc.requested, got)
		}
	}
}

func TestResolveManagementModelRefreshBypassesAliasCache(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	catalog := &resolverCatalog{detail: flashhub.Repository{
		Name: "qwen3", Version: "1.0.0",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}}
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/preload", nil)
	req.Header.Set("X-Flashcli-Repo", "xym/qwen3")
	if got, fail := s.resolveManagementModelRequest(context.Background(), req, "Qwen/Qwen3-8B", "xym/qwen3", false); fail != nil || got.Ref != "xym/qwen3:1.0.0" {
		t.Fatalf("first resolve = %+v fail=%+v", got, fail)
	}

	catalog.detail.Version = "1.0.1"
	if got, fail := s.resolveManagementModel(context.Background(), req, "Qwen/Qwen3-8B"); fail != nil || got.Ref != "xym/qwen3:1.0.0" {
		t.Fatalf("cached resolve = %+v fail=%+v", got, fail)
	}
	if catalog.calls != 1 {
		t.Fatalf("cached resolve called catalog: %d", catalog.calls)
	}
	// The repo hint is not part of the alias key: a request without it still
	// hits the same identity mapping.
	plain := httptest.NewRequest(http.MethodPost, "/api/v1/models/preload", nil)
	if got, fail := s.resolveManagementModel(context.Background(), plain, "Qwen/Qwen3-8B"); fail != nil || got.Ref != "xym/qwen3:1.0.0" {
		t.Fatalf("no-repo cached resolve = %+v fail=%+v", got, fail)
	}
	if catalog.calls != 1 {
		t.Fatalf("no-repo resolve called catalog: %d", catalog.calls)
	}

	got, fail := s.resolveManagementModelRequest(context.Background(), req, "Qwen/Qwen3-8B", "xym/qwen3", true)
	if fail != nil || got.Ref != "xym/qwen3:1.0.1" {
		t.Fatalf("fresh resolve = %+v fail=%+v", got, fail)
	}
	if catalog.calls != 2 {
		t.Fatalf("fresh resolve calls = %d", catalog.calls)
	}

	// A fresh resolve reports the FlashHub error instead of silently repairing
	// the pinned ref.
	catalog.err = errors.New("FlashHub https://x: HTTP 500")
	if _, fail := s.resolveManagementModelRequest(context.Background(), req, "Qwen/Qwen3-8B", "xym/qwen3", true); fail == nil {
		t.Fatal("fresh resolve must not fall back to the alias cache")
	}
}

func TestResolveModelPrefersLocalCachedMarkerOverCatalog(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	const (
		refStr    = "xym/minicpm_v47_1b_rtx:1.0.0"
		modelName = "openbmb/MiniCPM-V-4.7-1B"
		modelVer  = "1.0.0"
		deviceID  = "flc_test"
		cacheKey  = "minicpm_v47_1b_rtx/1.0.0"
	)
	writeLocalCachedModel(t, cacheKey, refStr, modelName, modelVer, modelref.DeviceTag(deviceID))
	catalog := &resolverCatalog{err: errors.New("FlashHub https://x: HTTP 404")}
	s := &Server{Catalog: catalog, DeviceID: deviceID}

	for _, tc := range []struct {
		name, requested, version string
	}{
		{"pinned-id", modelName + ":" + modelVer, ""},
		{"version-header", modelName, modelVer},
		{"versionless", modelName, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, fail := s.resolveModelWith(context.Background(), tc.requested, "", tc.version, false)
			if fail != nil {
				t.Fatal(fail)
			}
			if got.Ref != refStr || got.ModelName != modelName || got.Version != modelVer || got.Source != "cache" {
				t.Fatalf("resolved = %+v", got)
			}
		})
	}
	if catalog.calls != 0 {
		t.Fatalf("local cache called catalog %d times", catalog.calls)
	}

	// A different device tag does not reuse this device's cached marker.
	other := &Server{Catalog: catalog, DeviceID: "flc_other"}
	if _, fail := other.resolveModel(context.Background(), modelName+":"+modelVer, "", ""); fail == nil {
		t.Fatal("other device reused local cached marker")
	}
	if catalog.calls != 1 {
		t.Fatalf("other-device lookup calls = %d, want 1", catalog.calls)
	}

	// A version with no local marker is a real miss and asks FlashHub.
	if _, fail := s.resolveModel(context.Background(), modelName+":1.0.1", "", ""); fail == nil {
		t.Fatal("missing version did not ask FlashHub")
	}
	if catalog.calls != 2 {
		t.Fatalf("missing-version lookup calls = %d, want 2", catalog.calls)
	}

	// An explicit resync (fresh=true) bypasses local caches and reports the
	// catalog error instead.
	if _, fail := s.resolveModelWith(context.Background(), modelName, "", "", true); fail == nil {
		t.Fatal("fresh resolve used local cache")
	}
	if catalog.calls != 3 {
		t.Fatalf("fresh lookup calls = %d, want 3", catalog.calls)
	}
}

func TestResolveModelFailsClosedWhenDeviceIdentityUnavailable(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	const (
		refStr    = "xym/minicpm_v47_1b_rtx:1.0.0"
		modelName = "openbmb/MiniCPM-V-4.7-1B"
		modelVer  = "1.0.0"
	)
	writeLocalCachedModel(t, "minicpm_v47_1b_rtx/1.0.0", refStr, modelName, modelVer, "dev-other")
	storePath := filepath.Join(t.TempDir(), "device-id")
	if err := os.WriteFile(storePath, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{Catalog: nil, DeviceStorePath: storePath}
	got, fail := s.resolveModel(context.Background(), modelName+":"+modelVer, "", "")
	if fail == nil || fail.Code != "catalog_unavailable" || got.Source == "cache" || got.Ref != "" {
		t.Fatalf("unavailable identity resolved = %+v fail=%+v; want catalog_unavailable", got, fail)
	}
}

func TestResolveModelMissingVersion(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	catalog := &resolverCatalog{detail: flashhub.Repository{Name: "qwen3"}}
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}
	if _, fail := s.resolveModel(context.Background(), "Qwen/Qwen3", "", ""); fail == nil || fail.Code != "model_not_resolvable" {
		t.Fatalf("missing version = %+v", fail)
	}
}
