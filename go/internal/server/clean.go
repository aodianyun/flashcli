package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"net/http"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelref"
)

type cleanRequest struct {
	Models []string `json:"models"`
}

// cleanResult reports one external model id. The resolved bundle ref stays
// internal.
type cleanResult struct {
	Model         string `json:"model"`
	Removed       bool   `json:"removed"`
	FreedBytes    int64  `json:"freed_bytes"`
	Skipped       string `json:"skipped,omitempty"`
	SharedBundle  bool   `json:"shared_bundle,omitempty"`
	SharedWeights bool   `json:"shared_weights,omitempty"`
}

type storageCleanRequest struct {
	Targets []string `json:"targets"`
}

// cleanModels removes local bundle/weights/runtime caches for the requested
// model ids. Loaded or in-flight models are skipped; shared weights/runtime are
// kept while another cached bundle ref still references them.
func (s *Server) cleanModels(w http.ResponseWriter, r *http.Request) {
	var req cleanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Models) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "models is required"})
		return
	}
	if len(req.Models) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "too many models (max 100)"})
		return
	}
	loaded := map[string]bool{}
	for _, inst := range s.loaded() {
		loaded[inst.Ref] = true
	}
	store := s.preloads()
	results := make([]cleanResult, 0, len(req.Models))
	var total int64
	for _, raw := range req.Models {
		modelID := strings.TrimSpace(raw)
		if modelID == "" {
			continue
		}
		requested := modelID
		// Local-first: clean the cached refs for this identity without requiring
		// the catalog. A versionless id selects every cached version; a
		// versioned id selects only that version.
		refs := modelview.ModelRefs(modelID)
		if len(refs) == 0 {
			resolved, fail := s.resolveManagementModel(r.Context(), r, modelID)
			if fail != nil {
				results = append(results, cleanResult{Model: modelID, Skipped: fail.Code})
				continue
			}
			requested = resolved.Requested
			refs = []string{resolved.Ref}
		}
		skip := ""
		removed := false
		var freed int64
		var sharedBundle, sharedWeights bool
		for _, ref := range refs {
			switch {
			case store.state(ref) == preloadLoading:
				if skip == "" {
					skip = "preloading"
				}
				continue
			case loaded[ref]:
				if skip == "" {
					skip = "loaded"
				}
				continue
			case s.Manager != nil && s.Manager.Busy(ref):
				if skip == "" {
					skip = "busy"
				}
				continue
			}
			res, err := host.RemoveCachedRef(ref)
			if err != nil {
				if errors.Is(err, host.ErrNotCached) && store.state(ref) != preloadAbsent {
					// A stale preload intent can outlive its cache and still
					// show a row in the model view. Cleaning it removes that
					// intent.
					store.remove(ref)
					removed = true
					continue
				}
				if skip == "" {
					skip = err.Error()
				}
				continue
			}
			store.remove(ref)
			removed = res.Removed || removed
			freed += res.FreedBytes
			sharedBundle = sharedBundle || res.SharedBundle
			sharedWeights = sharedWeights || res.SharedWeights
		}
		if removed {
			total += freed
			fmt.Fprintf(LogSink(), "clean %s removed=true freed=%d\n", requested, freed)
			results = append(results, cleanResult{
				Model:         modelID,
				Removed:       true,
				FreedBytes:    freed,
				SharedBundle:  sharedBundle,
				SharedWeights: sharedWeights,
			})
			continue
		}
		if skip == "" {
			skip = "not_cached"
		}
		results = append(results, cleanResult{Model: modelID, Skipped: skip})
		fmt.Fprintf(LogSink(), "clean %s skipped: %s\n", requested, skip)
	}
	s.invalidateWSSnapshots()
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "freed_bytes": total})
}

// cleanStorage removes the shared cache group (downloads/Python/uv). Model
// runtimes are removed per model id by cleanModels, matching `flashcli bundle clean`.
func (s *Server) cleanStorage(w http.ResponseWriter, r *http.Request) {
	var req storageCleanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Targets) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "targets is required"})
		return
	}
	for _, target := range req.Targets {
		if target == "runtimes" || target == "all" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "model runtimes are removed per model id via /api/v1/models/clean"})
			return
		}
	}
	freed, err := host.CleanSharedCachesForDevice(req.Targets, modelref.DeviceTag(s.deviceQueryID(r.Context())))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	fmt.Fprintf(LogSink(), "clean shared %v freed=%d\n", req.Targets, freed)
	s.invalidateWSSnapshots()
	writeJSON(w, http.StatusOK, map[string]any{"freed_bytes": freed, "targets": req.Targets})
}
