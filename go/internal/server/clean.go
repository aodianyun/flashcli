package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/host"
)

type cleanRequest struct {
	Refs []string `json:"refs"`
}

type cleanResult struct {
	Ref           string `json:"ref"`
	Requested     string `json:"requested_model,omitempty"`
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
// refs. Loaded or in-flight models are skipped; shared weights/runtime are kept
// while another cached ref still references them.
func (s *Server) cleanModels(w http.ResponseWriter, r *http.Request) {
	var req cleanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Refs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "refs is required"})
		return
	}
	if len(req.Refs) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "too many refs (max 100)"})
		return
	}
	loaded := map[string]bool{}
	for _, inst := range s.loaded() {
		loaded[inst.Ref] = true
	}
	store := s.preloads()
	results := make([]cleanResult, 0, len(req.Refs))
	var total int64
	for _, raw := range req.Refs {
		requested := strings.TrimSpace(raw)
		if requested == "" {
			continue
		}
		resolved, fail := s.resolveManagementModel(r.Context(), r, requested)
		if fail != nil {
			results = append(results, cleanResult{Requested: requested, Skipped: fail.Code})
			continue
		}
		ref := resolved.Ref
		if s.preloads().state(ref) == preloadLoading {
			results = append(results, cleanResult{Ref: ref, Requested: requested, Skipped: "preloading"})
			fmt.Fprintf(LogSink(), "clean %s skipped: preloading\n", ref)
			continue
		}
		if loaded[ref] {
			results = append(results, cleanResult{Ref: ref, Requested: requested, Skipped: "loaded"})
			fmt.Fprintf(LogSink(), "clean %s skipped: loaded\n", ref)
			continue
		}
		if s.Manager != nil && s.Manager.Busy(ref) {
			results = append(results, cleanResult{Ref: ref, Requested: requested, Skipped: "busy"})
			fmt.Fprintf(LogSink(), "clean %s skipped: busy\n", ref)
			continue
		}
		res, err := host.RemoveCachedRef(ref)
		if err != nil {
			if errors.Is(err, host.ErrNotCached) && store.state(ref) != preloadAbsent {
				// A stale preload intent can outlive its cache and still show
				// a row in the model view. Cleaning it removes that row.
				store.remove(ref)
				results = append(results, cleanResult{Ref: ref, Requested: requested, Removed: true})
				fmt.Fprintf(LogSink(), "clean %s: dropped stale preload state\n", ref)
				continue
			}
			results = append(results, cleanResult{Ref: ref, Requested: requested, Skipped: err.Error()})
			fmt.Fprintf(LogSink(), "clean %s failed: %v\n", ref, err)
			continue
		}
		store.remove(ref)
		total += res.FreedBytes
		fmt.Fprintf(LogSink(), "clean %s removed=%v freed=%d\n", ref, res.Removed, res.FreedBytes)
		results = append(results, cleanResult{
			Ref:           ref,
			Requested:     requested,
			Removed:       res.Removed,
			FreedBytes:    res.FreedBytes,
			SharedBundle:  res.SharedBundle,
			SharedWeights: res.SharedWeights,
		})
	}
	s.invalidateWSSnapshots()
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "freed_bytes": total})
}

// cleanStorage removes the shared cache group (downloads/Python/uv). Model
// runtimes are removed per ref by cleanModels, matching `flashcli bundle clean`.
func (s *Server) cleanStorage(w http.ResponseWriter, r *http.Request) {
	var req storageCleanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Targets) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "targets is required"})
		return
	}
	for _, target := range req.Targets {
		if target == "runtimes" || target == "all" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "model runtimes are removed per ref via /v1/models/clean"})
			return
		}
	}
	freed, err := host.CleanSharedCaches(req.Targets)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	fmt.Fprintf(LogSink(), "clean shared %v freed=%d\n", req.Targets, freed)
	s.invalidateWSSnapshots()
	writeJSON(w, http.StatusOK, map[string]any{"freed_bytes": freed, "targets": req.Targets})
}
