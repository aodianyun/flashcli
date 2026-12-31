package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/host"
)

// Puller performs a bundle pull. It is an interface for tests and future
// remote/agent implementations.
type Puller interface {
	Pull(context.Context, string, host.PullOptions) (host.PullResult, error)
}

type hostPuller struct{}

func (hostPuller) Pull(ctx context.Context, ref string, opts host.PullOptions) (host.PullResult, error) {
	return host.Pull(ctx, ref, opts)
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	if s.Jobs == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "job not found"})
		return
	}
	j, ok := s.Jobs.Get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "job not found"})
		return
	}
	writeJSON(w, http.StatusOK, j.snapshot(true))
}

// jobList returns local jobs with state/type/model/app filters, pagination and
// the retention window. Browser refresh/another client can recover in-flight
// and recent jobs from this list plus GET /api/v1/jobs/{id} and its SSE events.
func (s *Server) jobList(w http.ResponseWriter, r *http.Request) {
	if s.Jobs == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "jobs are not configured"})
		return
	}
	q := r.URL.Query()
	filter := JobFilter{Type: strings.TrimSpace(q.Get("type")), Model: strings.TrimSpace(q.Get("model")), App: strings.TrimSpace(q.Get("app")), Limit: 50}
	for _, key := range []string{"state", "status"} {
		for _, raw := range q[key] {
			for _, item := range strings.Split(raw, ",") {
				if st := strings.TrimSpace(item); st != "" {
					filter.States = append(filter.States, st)
				}
			}
		}
	}
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			writeError(w, http.StatusBadRequest, errors.New("limit must be an integer between 1 and 200"))
			return
		}
		filter.Limit = n
	}
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, errors.New("offset must be a non-negative integer"))
			return
		}
		filter.Offset = n
	}
	writeJSON(w, http.StatusOK, s.Jobs.List(filter))
}

// retryJob retries a failed/canceled job. Retrying an active job returns the
// existing job id and never starts a duplicate download for the same model.
func (s *Server) retryJob(w http.ResponseWriter, r *http.Request) {
	if s.Jobs == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "jobs are not configured"})
		return
	}
	j, ok := s.Jobs.Get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "job not found"})
		return
	}
	state := j.state()
	if state == "running" || state == "canceling" {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"job_id": j.ID, "state": "running", "reused": true,
		})
		return
	}
	j.mu.Lock()
	retryFn := j.retry
	retryable := j.Retryable
	typ, model, app, ref := j.Type, j.Model, j.App, j.Ref
	j.mu.Unlock()
	if !retryable || retryFn == nil {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "job is not retryable", "code": "not_retryable", "job_id": j.ID, "state": state,
		})
		return
	}
	target := model
	if target == "" {
		target = app
	}
	if target == "" {
		target = ref
	}
	if existing := s.Jobs.FindRunning(typ, target); existing != nil {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"job_id": existing.ID, "state": "running", "retried_from": j.ID, "reused": true,
		})
		return
	}
	newID, err := retryFn()
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": err.Error(), "code": "retry_failed", "job_id": j.ID,
		})
		return
	}
	if newID == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"job_id": "", "state": "done", "retried_from": j.ID,
		})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": newID, "state": "running", "retried_from": j.ID,
	})
}

func (s *Server) jobEvents(w http.ResponseWriter, r *http.Request) {
	j, ok := s.Jobs.Get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "job not found"})
		return
	}
	history, ch, done := j.subscribe()
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, http.ErrNotSupported)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	for _, ev := range history {
		_, _ = w.Write([]byte("event: progress\n"))
		_ = enc.Encode(ev)
		_, _ = w.Write([]byte("\n"))
	}
	flusher.Flush()
	for {
		select {
		case ev, open := <-ch:
			if !open {
				_, _ = w.Write([]byte("event: done\n"))
				_, _ = w.Write([]byte("data: {}\n\n"))
				flusher.Flush()
				return
			}
			_, _ = w.Write([]byte("event: progress\n"))
			_ = enc.Encode(ev)
			_, _ = w.Write([]byte("\n"))
			flusher.Flush()
		case <-done:
			// drain channel until closed; done is closed at the same time
			for ev := range ch {
				_, _ = w.Write([]byte("event: progress\n"))
				_ = enc.Encode(ev)
				_, _ = w.Write([]byte("\n"))
			}
			_, _ = w.Write([]byte("event: done\n"))
			_, _ = w.Write([]byte("data: {}\n\n"))
			flusher.Flush()
			return
		case <-r.Context().Done():
			return
		}
	}
}
