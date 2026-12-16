package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelref"
)

type cleanRequest struct {
	Models []string `json:"models"`
	Parts  []string `json:"parts,omitempty"`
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
	runtimeCacheOnly := false
	if len(req.Parts) > 0 {
		seenAll, seenRuntimeCache := false, false
		for _, rawPart := range req.Parts {
			switch strings.ToLower(strings.TrimSpace(rawPart)) {
			case "all":
				seenAll = true
			case "runtime_cache":
				seenRuntimeCache = true
			default:
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error": "parts values must be 'all' or 'runtime_cache'",
				})
				return
			}
		}
		if seenRuntimeCache && !seenAll {
			runtimeCacheOnly = true
		}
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
		// versioned id selects only that version. Pending preload intents are
		// included even before their marker exists.
		refs := s.localModelRefs(modelID)
		if len(refs) == 0 {
			results = append(results, cleanResult{Model: modelID, Skipped: "not_cached"})
			serverLogf("clean %s skipped: not_cached", modelID)
			continue
		}
		skip := ""
		removed := false
		var freed int64
		var sharedBundle, sharedWeights bool
		removedRefs := make([]string, 0, len(refs))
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
			if runtimeCacheOnly {
				rcFreed, rcPaths, rcErr := host.RemoveRuntimeCache(ref, false)
				if rcErr != nil {
					if skip == "" {
						skip = rcErr.Error()
					}
					continue
				}
				if len(rcPaths) == 0 {
					if skip == "" {
						skip = "no_runtime_cache"
					}
					continue
				}
				removed = true
				freed += rcFreed
				removedRefs = append(removedRefs, ref)
				continue
			}
			res, err := host.RemoveCachedRef(ref)
			if err != nil {
				if errors.Is(err, host.ErrNotCached) && store.state(ref) != preloadAbsent {
					// A stale preload intent can outlive its cache and still
					// show a row in the model view. Cleaning it removes that
					// intent.
					store.remove(ref)
					removedRefs = append(removedRefs, ref)
					removed = true
					continue
				}
				if skip == "" {
					skip = err.Error()
				}
				continue
			}
			store.remove(ref)
			removedRefs = append(removedRefs, ref)
			removed = res.Removed || removed
			freed += res.FreedBytes
			sharedBundle = sharedBundle || res.SharedBundle
			sharedWeights = sharedWeights || res.SharedWeights
		}
		if !runtimeCacheOnly {
			s.forgetAliases(r.Context(), removedRefs...)
		}
		for _, removedRef := range removedRefs {
			s.invalidateBundleInfoCache(removedRef)
		}
		if removed {
			total += freed
			serverLogf("clean %s removed=true freed=%d", requested, freed)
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
		serverLogf("clean %s skipped: %s", requested, skip)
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
	serverLogf("clean shared %v freed=%d", req.Targets, freed)
	s.invalidateWSSnapshots()
	writeJSON(w, http.StatusOK, map[string]any{"freed_bytes": freed, "targets": req.Targets})
}
