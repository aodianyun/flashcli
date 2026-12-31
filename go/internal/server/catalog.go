package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

// CatalogSource is the public FlashHub catalog used by /api/v1/catalog.
type CatalogSource interface {
	ListModels(context.Context, string, string, int, string, int, int) ([]flashhub.Repository, int, int, error)
	GetModel(context.Context, string, string, string, string, string) (flashhub.Repository, error)
	ListTags(context.Context) ([]flashhub.Tag, error)
	PutDevice(context.Context, string, flashhub.DeviceReport) error
}

func (s *Server) catalogRepos(w http.ResponseWriter, r *http.Request) {
	if s.Catalog == nil {
		http.Error(w, "catalog is not configured", http.StatusNotImplemented)
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("page_size"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	tagID, _ := strconv.Atoi(q.Get("tag"))
	repos, total, orgID, err := s.Catalog.ListModels(r.Context(), s.deviceQueryID(r.Context()),
		q.Get("q"), tagID, q.Get("sort"), page, pageSize)
	if err != nil {
		s.recordCatalogDiagnostic(r, "list_models", "", err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if repos == nil {
		// Empty search results must serialize as [] so clients can tell
		// "no matches" apart from a failed request.
		repos = []flashhub.Repository{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"repos":           repos,
		"total":           total,
		"page":            page,
		"page_size":       pageSize,
		"organization_id": orgID,
	})
}

func (s *Server) catalogTags(w http.ResponseWriter, r *http.Request) {
	if s.Catalog == nil {
		http.Error(w, "catalog is not configured", http.StatusNotImplemented)
		return
	}
	tags, err := s.Catalog.ListTags(r.Context())
	if err != nil {
		s.recordCatalogDiagnostic(r, "list_tags", "", err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if tags == nil {
		tags = []flashhub.Tag{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

func (s *Server) catalogModel(w http.ResponseWriter, r *http.Request) {
	if s.Catalog == nil {
		http.Error(w, "catalog is not configured", http.StatusNotImplemented)
		return
	}
	namespace := strings.TrimSpace(r.PathValue("namespace"))
	model := strings.TrimSpace(r.PathValue("model"))
	if namespace == "" || model == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid model identifier"})
		return
	}
	q := r.URL.Query()
	repo, err := s.Catalog.GetModel(r.Context(), namespace, model, q.Get("version"), q.Get("repo"), s.deviceQueryID(r.Context()))
	if err != nil {
		s.recordCatalogDiagnostic(r, "get_model", namespace+"/"+model, err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	versions := []flashhub.Version{}
	if repo.Version != "" {
		versions = append(versions, flashhub.Version{
			ID: repo.VersionID, Version: repo.Version, Size: repo.Size,
			FileCount: repo.FileCount, Status: "public",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"repo":     repo,
		"versions": versions,
		"total":    len(versions),
	})
}

func catalogTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline")
}

func (s *Server) recordCatalogDiagnostic(r *http.Request, operation, model string, err error) {
	event := "catalog_error"
	message := ""
	if err != nil {
		message = err.Error()
		if catalogTimeout(err) {
			event = "catalog_timeout"
		} else if strings.Contains(strings.ToLower(message), "http 404") {
			event = "model_not_found"
		}
	}
	s.recordDiagnostic(DiagnosticEvent{
		Level: "error", Kind: "catalog", Event: event,
		RequestID: requestIDFromHeader(r), Model: model, Message: message,
		Details: map[string]any{"operation": operation},
	})
}
