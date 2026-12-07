package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

type fakeCatalog struct{}

func (fakeCatalog) ListModels(context.Context, string, string, int, string, int, int) ([]flashhub.Repository, int, int, error) {
	return []flashhub.Repository{{
		ID: 5, Name: "pi05_libero", Namespace: "flashcli-bundle", ModelName: "lerobot/pi05",
		VersionCount: 4, LatestVersion: "1.0.4", Tags: []flashhub.Tag{{ID: 1, Name: "VLA"}},
	}}, 1, 7, nil
}

func (fakeCatalog) GetModel(context.Context, string, string, string, string, string) (flashhub.Repository, error) {
	return flashhub.Repository{
		ID: 5, Name: "pi05_libero", Namespace: "flashcli-bundle", ModelName: "lerobot/pi05",
		Version: "1.0.4", VersionID: 26, Size: 471834099, FileCount: 52,
	}, nil
}

func (fakeCatalog) ListTags(context.Context) ([]flashhub.Tag, error) {
	return []flashhub.Tag{{ID: 1, Name: "VLA", NameCN: "VLA"}}, nil
}

func (fakeCatalog) PutDevice(context.Context, string, flashhub.DeviceReport) error { return nil }

type emptyCatalog struct{}

func (emptyCatalog) ListModels(context.Context, string, string, int, string, int, int) ([]flashhub.Repository, int, int, error) {
	return nil, 0, 0, nil
}

func (emptyCatalog) GetModel(context.Context, string, string, string, string, string) (flashhub.Repository, error) {
	return flashhub.Repository{}, nil
}

func (emptyCatalog) ListTags(context.Context) ([]flashhub.Tag, error) {
	return nil, nil
}

func (emptyCatalog) PutDevice(context.Context, string, flashhub.DeviceReport) error { return nil }

func TestCatalogEmptyResultIsAnArray(t *testing.T) {
	s := &Server{Catalog: emptyCatalog{}, DeviceID: "flc_test"}
	h := s.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/catalog?q=spark_x26_1p7b&tag=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Repos json.RawMessage `json:"repos"`
		Total int             `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if string(payload.Repos) != "[]" {
		t.Fatalf("repos = %s, want [] (no matches is not an error)", payload.Repos)
	}
	if payload.Total != 0 {
		t.Fatalf("total = %d, want 0", payload.Total)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/catalog/tags", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("tags status = %d", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, `"tags":[]`) {
		t.Fatalf("tags = %s, want []", body)
	}
}

func TestCatalogEndpoints(t *testing.T) {
	s := &Server{Catalog: fakeCatalog{}, DeviceID: "flc_test"}
	h := s.Handler()
	for _, path := range []string{
		"/api/v1/catalog?q=pi05",
		"/api/v1/catalog/tags",
		"/api/v1/catalog/lerobot/pi05",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s", path, rec.Code, rec.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if len(payload) == 0 {
			t.Fatalf("%s: empty payload", path)
		}
		if body := rec.Body.String(); strings.Contains(body, "device_id") {
			t.Fatalf("%s: internal device_id leaked: %s", path, body)
		}
	}
}
