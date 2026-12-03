package runtimecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	defaultHealthTimeout = 30 * time.Second
	defaultPollInterval  = 250 * time.Millisecond
)

var errNotInstalled = errors.New("runtime is not installed; run flashserver-setup install")

// Options configures the control-plane HTTP server.
type Options struct {
	Adapter       Adapter
	Service       string
	Version       string
	APIURL        string
	APIToken      string
	Token         string
	HealthTimeout time.Duration
	PollInterval  time.Duration
}

// Server is the local runtime control plane. It serializes lifecycle
// operations and publishes status changes over SSE.
type Server struct {
	opts Options

	opMu sync.Mutex

	mu          sync.Mutex
	subscribers map[chan Event]struct{}
	status      Status
	seq         uint64
}

// New creates a control-plane server. The adapter, service name and API URL are
// required; token defaults to no authentication for local tests/single-user
// development.
func New(opts Options) *Server {
	if opts.Service == "" {
		opts.Service = "flashserver"
	}
	if opts.HealthTimeout <= 0 {
		opts.HealthTimeout = defaultHealthTimeout
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPollInterval
	}
	return &Server{
		opts:        opts,
		subscribers: make(map[chan Event]struct{}),
		status: Status{
			Schema:    1,
			State:     StateAbsent,
			Service:   opts.Service,
			UpdatedAt: time.Now().UTC(),
		},
	}
}

// Handler returns the authenticated JSON/SSE API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/runtime/status", s.auth(s.handleStatus))
	mux.HandleFunc("/v1/runtime/ensure", s.auth(s.handleEnsure))
	mux.HandleFunc("/v1/runtime/start", s.auth(s.handleStart))
	mux.HandleFunc("/v1/runtime/stop", s.auth(s.handleStop))
	mux.HandleFunc("/v1/runtime/restart", s.auth(s.handleRestart))
	mux.HandleFunc("/v1/runtime/logs", s.auth(s.handleLogs))
	mux.HandleFunc("/v1/runtime/events", s.auth(s.handleEvents))
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opts.Token != "" {
			got := r.Header.Get("X-Flashcli-Token")
			if got == "" {
				got = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			}
			if got != s.opts.Token {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid or missing token")
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
		return
	}
	st, err := s.refresh(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "STATUS_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleEnsure(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
		return
	}
	st, err := s.ensure(r.Context())
	if err != nil {
		s.operationError(w, err, st)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
		return
	}
	st, err := s.start(r.Context())
	if err != nil {
		s.operationError(w, err, st)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
		return
	}
	st, err := s.stop(r.Context())
	if err != nil {
		s.operationError(w, err, st)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
		return
	}
	st, err := s.restart(r.Context())
	if err != nil {
		s.operationError(w, err, st)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
		return
	}
	tail := 200
	if v := r.URL.Query().Get("tail"); v != "" {
		_, _ = fmt.Sscanf(v, "%d", &tail)
	}
	logs, err := s.opts.Adapter.Logs(r.Context(), tail)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "LOGS_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"service": s.opts.Service, "tail": tail, "logs": logs})
}

func (s *Server) operationError(w http.ResponseWriter, err error, st Status) {
	code := "OPERATION_FAILED"
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, errNotInstalled):
		code = "NOT_INSTALLED"
		status = http.StatusConflict
	case errors.Is(err, context.DeadlineExceeded):
		code = "TIMEOUT"
		status = http.StatusGatewayTimeout
	}
	payload := map[string]any{
		"error":  APIError{Code: code, Message: err.Error()},
		"status": st,
	}
	writeJSON(w, status, payload)
}

func (s *Server) ensure(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	st, err := s.refresh(ctx)
	if err != nil {
		return st, err
	}
	if !st.ServiceInstalled {
		return st, errNotInstalled
	}
	if st.State == StateReady {
		return st, nil
	}
	if !st.ServiceActive {
		if err := s.opts.Adapter.Start(ctx); err != nil {
			return s.fail(err)
		}
	}
	return s.waitFor(ctx, func(st Status) bool { return st.State == StateReady })
}

func (s *Server) start(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	st, err := s.refresh(ctx)
	if err != nil {
		return st, err
	}
	if !st.ServiceInstalled {
		return st, errNotInstalled
	}
	if st.State == StateReady {
		return st, nil
	}
	if err := s.opts.Adapter.Start(ctx); err != nil {
		return s.fail(err)
	}
	return s.waitFor(ctx, func(st Status) bool { return st.State == StateReady })
}

func (s *Server) stop(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	st, err := s.refresh(ctx)
	if err != nil {
		return st, err
	}
	if !st.ServiceInstalled {
		return st, errNotInstalled
	}
	if !st.ServiceActive {
		return st, nil
	}
	if err := s.opts.Adapter.Stop(ctx); err != nil {
		return s.fail(err)
	}
	return s.waitFor(ctx, func(st Status) bool { return !st.ServiceActive })
}

func (s *Server) restart(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	st, err := s.refresh(ctx)
	if err != nil {
		return st, err
	}
	if !st.ServiceInstalled {
		return st, errNotInstalled
	}
	if err := s.opts.Adapter.Restart(ctx); err != nil {
		return s.fail(err)
	}
	return s.waitFor(ctx, func(st Status) bool { return st.State == StateReady })
}

func (s *Server) fail(err error) (Status, error) {
	st, _ := s.refresh(context.Background())
	st.State = StateFailed
	st.Error = err.Error()
	st = s.setStatus(st)
	return st, err
}

func (s *Server) waitFor(ctx context.Context, done func(Status) bool) (Status, error) {
	deadline := time.Now().Add(s.opts.HealthTimeout)
	for {
		st, err := s.refresh(ctx)
		if err != nil {
			return st, err
		}
		if done(st) {
			return st, nil
		}
		if time.Now().After(deadline) {
			return st, fmt.Errorf("timed out waiting for service state (last=%s): %w", st.State, context.DeadlineExceeded)
		}
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(s.opts.PollInterval):
		}
	}
}

func (s *Server) refresh(ctx context.Context) (Status, error) {
	installed, ierr := s.opts.Adapter.Installed(ctx)
	active, aerr := s.opts.Adapter.Active(ctx)
	health := false
	if active {
		health = s.health(ctx)
	}

	st := Status{
		Schema:           1,
		Version:          s.opts.Version,
		APIURL:           s.opts.APIURL,
		Service:          s.opts.Service,
		ServiceInstalled: installed,
		ServiceActive:    active,
		Health:           health,
		UpdatedAt:        time.Now().UTC(),
	}

	switch {
	case ierr != nil:
		st.State = StateFailed
		st.Error = ierr.Error()
	case aerr != nil:
		st.State = StateFailed
		st.Error = aerr.Error()
	case !installed:
		st.State = StateAbsent
	case active && health:
		st.State = StateReady
	case active:
		st.State = StateStarting
	default:
		st.State = StateStopped
	}

	return s.setStatus(st), nil
}

func (s *Server) health(ctx context.Context) bool {
	if s.opts.APIURL == "" {
		return false
	}
	url := strings.TrimRight(s.opts.APIURL, "/") + "/health"
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	if s.opts.APIToken != "" {
		req.Header.Set("X-Flashcli-Token", s.opts.APIToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 400
}

func (s *Server) setStatus(st Status) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Schema = 1
	st.UpdatedAt = time.Now().UTC()
	if sameStatus(s.status, st) {
		st.Seq = s.status.Seq
		return st
	}
	s.seq++
	st.Seq = s.seq
	s.status = st
	for ch := range s.subscribers {
		select {
		case ch <- Event{Type: "status", Status: st}:
		default:
		}
	}
	return st
}

func sameStatus(a, b Status) bool {
	return a.State == b.State &&
		a.Version == b.Version &&
		a.APIURL == b.APIURL &&
		a.Service == b.Service &&
		a.ServiceInstalled == b.ServiceInstalled &&
		a.ServiceActive == b.ServiceActive &&
		a.Health == b.Health &&
		a.RebootRequired == b.RebootRequired &&
		a.Error == b.Error
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "STREAM_UNSUPPORTED", "streaming is not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ch := make(chan Event, 16)
	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	initial := s.status
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.subscribers, ch)
		s.mu.Unlock()
	}()

	if st, err := s.refresh(r.Context()); err == nil {
		initial = st
	}
	writeSSE(w, flusher, Event{Type: "status", Status: initial})

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			writeSSE(w, flusher, ev)
		case <-ticker.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, ev Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	if ev.Status.Seq > 0 {
		fmt.Fprintf(w, "id: %d\n", ev.Status.Seq)
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
	flusher.Flush()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, ErrorResponse{Error: APIError{Code: code, Message: message}})
}
