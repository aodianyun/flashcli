package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/gpu"
)

func (s *Server) analytics() *analyticsStore {
	s.analyticsMu.Lock()
	defer s.analyticsMu.Unlock()
	if s.analyticsDB != nil {
		return s.analyticsDB
	}
	if s.analyticsDisabled {
		return nil
	}
	store, err := openAnalyticsStore(s.AnalyticsPath)
	if err != nil {
		s.analyticsDisabled = true
		serverLogf("analytics disabled: %v", err)
		return nil
	}
	s.analyticsDB = store
	return store
}

func (s *Server) closeAnalytics() {
	s.analyticsMu.Lock()
	defer s.analyticsMu.Unlock()
	if s.analyticsDB != nil {
		_ = s.analyticsDB.Close()
		s.analyticsDB = nil
	}
}

func (s *Server) logAnalyticsError(err error) {
	if err == nil {
		return
	}
	s.analyticsErrOnce.Do(func() {
		serverLogf("analytics record failed: %v", err)
	})
}

func (s *Server) metricsSummary(w http.ResponseWriter, r *http.Request) {
	out, err := s.analytics().Summary(r.Context(), time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) metricsTimeseries(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	rng, err := parseAnalyticsRange(r.URL.Query(), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	points, interval, err := s.analytics().Timeseries(r.Context(), rng, r.URL.Query().Get("interval"), now)
	if err != nil {
		if errors.Is(err, errInvalidTimeRange) || errors.Is(err, errRangeTooLarge) {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if rng.From.UnixMilli() <= 0 && len(points) > 0 {
		if t, perr := time.Parse(time.RFC3339, points[0].Time); perr == nil {
			rng.From = t
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"from":     formatAnalyticsTime(rng.From),
		"to":       formatAnalyticsTime(rng.To),
		"range":    rng.Label,
		"interval": interval,
		"points":   points,
	})
}

func (s *Server) metricsApps(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	rng, err := parseAnalyticsRange(r.URL.Query(), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	out, err := s.analytics().Apps(r.Context(), rng, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) metricsCategories(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	rng, err := parseAnalyticsRange(r.URL.Query(), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	out, err := s.analytics().Categories(r.Context(), rng)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) metricsOutcomes(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	rng, err := parseAnalyticsRange(r.URL.Query(), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	out, err := s.analytics().Outcomes(r.Context(), rng)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) requestRecords(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	now := time.Now()
	filter := requestFilter{Limit: 50}
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			writeError(w, http.StatusBadRequest, errors.New("limit must be an integer between 1 and 500"))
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
	if q.Get("range") != "" {
		rng, err := parseAnalyticsRange(q, now)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		filter.From, filter.To = &rng.From, &rng.To
	} else {
		loc := now.Location()
		if raw := strings.TrimSpace(q.Get("from")); raw != "" {
			t, err := parseTimeParam(raw, loc)
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
			filter.From = &t
		}
		if raw := strings.TrimSpace(q.Get("to")); raw != "" {
			t, err := parseTimeParam(raw, loc)
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
			filter.To = &t
		}
		if filter.From != nil && filter.To != nil && filter.To.Before(*filter.From) {
			writeError(w, http.StatusBadRequest, errors.New("to must not be before from"))
			return
		}
	}
	filter.App = strings.TrimSpace(q.Get("app"))
	filter.Model = strings.TrimSpace(q.Get("model"))
	filter.RequestID = strings.TrimSpace(q.Get("request_id"))
	if raw := strings.TrimSpace(q.Get("category")); raw != "" {
		filter.Category = normalizeCategory(raw)
		if filter.Category == "" {
			filter.Category = strings.ToLower(raw)
		}
	}
	filter.Status = strings.TrimSpace(q.Get("status"))
	out, err := s.analytics().ListRequests(r.Context(), filter)
	if err != nil {
		if errors.Is(err, errInvalidTimeRange) || errors.Is(err, errInvalidQuery) {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// requestDetail serves GET /api/v1/requests/{request_id}: the latest completed
// record for one request correlation id, including request phase timing.
func (s *Server) requestDetail(w http.ResponseWriter, r *http.Request) {
	requestID := strings.TrimSpace(r.PathValue("id"))
	if requestID == "" {
		writeError(w, http.StatusBadRequest, errors.New("request_id is required"))
		return
	}
	out, err := s.analytics().ListRequests(r.Context(), requestFilter{RequestID: requestID, Limit: 1})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if len(out.Requests) == 0 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "request not found"})
		return
	}
	writeJSON(w, http.StatusOK, out.Requests[0])
}

// loadedWithStats enriches resident instances with the latest VRAM usage from
// the GPU process table and the recent output speed from request analytics.
func (s *Server) loadedWithStats(ctx context.Context) []InstanceInfo {
	insts := s.loaded()
	if len(insts) == 0 {
		return insts
	}
	vram := map[int]int64{}
	for _, proc := range s.gpuProcesses(ctx) {
		vram[proc.PID] += proc.MemoryBytes
	}
	var speeds map[string]float64
	if store := s.analytics(); store != nil {
		speeds = store.RecentModelSpeeds(ctx, time.Now())
	}
	for i := range insts {
		insts[i].VRAMBytes = vram[insts[i].PID]
		if speeds != nil {
			insts[i].OutputTokensPerSecond = speeds[insts[i].Model]
		}
		if s.Scheduler != nil {
			insts[i].ActiveRequests = s.Scheduler.ActiveRequests(insts[i].Ref)
		}
	}
	return insts
}

// gpuProcesses returns the CUDA process list with a short cache so polling
// model endpoints does not re-probe GPU processes on every request.
func (s *Server) gpuProcesses(ctx context.Context) []gpu.Process {
	s.procMu.Lock()
	if !s.procAt.IsZero() && time.Since(s.procAt) < 2*time.Second {
		cached := append([]gpu.Process(nil), s.procCache...)
		s.procMu.Unlock()
		return cached
	}
	s.procMu.Unlock()
	probe := gpu.Processes
	if s.GPUProcesses != nil {
		probe = s.GPUProcesses
	}
	procs, err := probe(ctx)
	if err != nil || procs == nil {
		procs = []gpu.Process{}
	}
	s.procMu.Lock()
	s.procCache = append([]gpu.Process(nil), procs...)
	s.procAt = time.Now()
	s.procMu.Unlock()
	return procs
}
