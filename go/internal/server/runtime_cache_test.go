package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

func writeServerRuntimeCacheFixture(t *testing.T, capacity float64, payload int) (root, derived, weights string) {
	t.Helper()
	root = filepath.Join(paths.Bundles(), "demo", "1.0.0")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestData := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "demo",
		"defaults": map[string]any{
			"runtime_cache": map[string]any{"capacity_bytes": capacity},
		},
		"environments": map[string]any{"linux": map[string]any{"runtime": "runtime/linux"}},
	}
	blob, _ := json.Marshal(manifestData)
	if err := os.WriteFile(filepath.Join(root, "flashcli-bundle.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref": "xym/demo:1.0.0", "cache_key": "demo/1.0.0", "bundle_root": root,
		"weights_key": "demo/1.0.0",
		"model_name":  "xym/demo", "model_version": "1.0.0",
		"model_id":  "xym/demo:1.0.0",
		"model_ids": []string{"xym/demo", "xym/demo:1.0.0"},
	})
	if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	derived = filepath.Join(paths.Models(), "derived", "demo", "1.0.0")
	if err := os.MkdirAll(derived, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(derived, "cache.bin"), make([]byte, payload), 0o644); err != nil {
		t.Fatal(err)
	}
	weights = filepath.Join(paths.Models(), "store", "huggingface", "org__demo@main-00000000")
	if err := os.MkdirAll(weights, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, derived, weights
}

func TestServerModelRuntimeCacheFieldsAndStorage(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	_, _, _ = writeServerRuntimeCacheFixture(t, 100, 150)
	s := &Server{Source: defaultSource{}}
	h := s.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("models status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || len(payload.Models) != 1 {
		t.Fatalf("payload=%s err=%v", rec.Body.String(), err)
	}
	row := payload.Models[0]
	if row["runtime_cache_bytes"] != float64(150) || row["runtime_cache_capacity_bytes"] != float64(100) || row["runtime_cache_over_capacity"] != true {
		t.Fatalf("row=%v", row)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/storage", nil))
	var storage struct {
		Areas []map[string]any `json:"areas"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &storage); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, area := range storage.Areas {
		if area["name"] == "runtime_cache" && area["rollup"] == true && area["bytes"] == float64(150) {
			found = true
		}
	}
	if !found {
		t.Fatalf("storage areas=%v", storage.Areas)
	}
}

func TestServerCleanRuntimeCachePartOnly(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	root, derived, weights := writeServerRuntimeCacheFixture(t, 1024, 10)
	s := &Server{Catalog: identityCatalog{}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/clean",
		strings.NewReader(`{"models":["xym/demo:1.0.0"],"parts":["runtime_cache"]}`))
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Results []cleanResult `json:"results"`
		Freed   int64         `json:"freed_bytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Results) != 1 || !payload.Results[0].Removed || payload.Freed <= 0 {
		t.Fatalf("payload=%+v", payload)
	}
	if _, err := os.Stat(derived); !os.IsNotExist(err) {
		t.Fatalf("derived cache still exists: %v", err)
	}
	for _, p := range []string{root, weights} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("runtime-cache-only clean removed %s: %v", p, err)
		}
	}
}

func TestServerCleanInvalidParts(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	s := &Server{Catalog: identityCatalog{}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/clean",
		strings.NewReader(`{"models":["xym/demo:1.0.0"],"parts":["bogus"]}`))
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestServerCleanRuntimeCachePartKeepsBusyGuards(t *testing.T) {
	cases := []struct {
		name string
		set  func(s *Server, ref string)
		skip string
	}{
		{
			name: "preloading",
			set: func(s *Server, ref string) {
				store := newPreloadStore("")
				store.models[ref] = &preloadEntry{Model: "xym/demo:1.0.0", State: preloadLoading}
				s.Preload = store
			},
			skip: "preloading",
		},
		{
			name: "loaded",
			set: func(s *Server, ref string) {
				s.Manager = &Manager{instances: map[string]*instance{
					ref: {ref: ref, process: &fakeServe{ref: ref, endpoint: "http://127.0.0.1:1"}},
				}}
			},
			skip: "loaded",
		},
		{
			name: "busy",
			set: func(s *Server, ref string) {
				s.Manager = &Manager{loading: map[string]chan struct{}{ref: make(chan struct{})}}
			},
			skip: "busy",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FLASHCLI_HOME", t.TempDir())
			_, derived, _ := writeServerRuntimeCacheFixture(t, 1024, 10)
			s := &Server{Catalog: identityCatalog{}}
			tc.set(s, "xym/demo:1.0.0")
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/models/clean",
				strings.NewReader(`{"models":["xym/demo:1.0.0"],"parts":["runtime_cache"]}`))
			s.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var payload struct {
				Results []cleanResult `json:"results"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if len(payload.Results) != 1 || payload.Results[0].Removed || payload.Results[0].Skipped != tc.skip {
				t.Fatalf("results=%+v want skip %q", payload.Results, tc.skip)
			}
			if _, err := os.Stat(derived); err != nil {
				t.Fatalf("busy guard removed derived cache: %v", err)
			}
		})
	}
}

func TestServerCleanDefaultRemovesRuntimeCache(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	root, derived, _ := writeServerRuntimeCacheFixture(t, 1024, 10)
	s := &Server{Catalog: identityCatalog{}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/clean",
		strings.NewReader(`{"models":["xym/demo:1.0.0"]}`))
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	for _, p := range []string{root, derived} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("default clean kept %s: %v", p, err)
		}
	}
}

func TestServerCleanRuntimeCachePartNoCacheSkipped(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	_, derived, _ := writeServerRuntimeCacheFixture(t, 1024, 10)
	if err := os.RemoveAll(derived); err != nil {
		t.Fatal(err)
	}
	s := &Server{Catalog: identityCatalog{}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/clean",
		strings.NewReader(`{"models":["xym/demo:1.0.0"],"parts":["runtime_cache"]}`))
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Results []cleanResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Results) != 1 || payload.Results[0].Skipped != "no_runtime_cache" {
		t.Fatalf("results=%+v", payload.Results)
	}
}
