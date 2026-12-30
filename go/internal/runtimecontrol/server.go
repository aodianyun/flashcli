package runtimecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/lockfile"
	"github.com/aodianyun/flashcli/go/internal/version"
)

const (
	defaultHealthTimeout    = 30 * time.Second
	defaultOperationTimeout = 2 * time.Hour
	defaultPollInterval     = 250 * time.Millisecond
)

var (
	errNotInstalled         = errors.New("runtime is not installed; run flashserver-setup install")
	errInstallUnsupported   = errors.New("runtime install is not configured; install flashserver-setup next to flashserver-agent")
	errIncompatible         = errors.New("runtime is below min_compatible; upgrade the runtime")
	errAutostartUnsupported = errors.New("autostart is not supported by this service adapter")
	errRefreshUnsupported   = errors.New("device identity refresh is not configured; upgrade flashserver-agent/setup")
)

// Options configures the control-plane HTTP server.
type Options struct {
	Adapter       Adapter
	Operator      Operator
	Service       string
	Version       string
	MinCompatible string
	APIURL        string
	APIToken      string
	Token         string
	HealthTimeout time.Duration
	// OperationTimeout bounds an install after it is detached from the
	// HTTP request, so a client disconnect cannot kill setup mid-write.
	OperationTimeout  time.Duration
	PollInterval      time.Duration
	HeartbeatInterval time.Duration
	// LockPath serializes mutations across Agent/setup processes. Empty
	// disables the cross-process lock (tests).
	LockPath string
}

// Server is the local runtime control plane. It serializes lifecycle
// operations and publishes status changes over SSE.
type Server struct {
	opts Options

	opMu sync.Mutex

	mu             sync.Mutex
	subscribers    map[chan Event]struct{}
	status         Status
	progress       *Progress
	seq            uint64
	progressSeq    uint64
	rebootRequired bool
	// refreshRestartPending survives a failed adapter restart after setup
	// already persisted the new identity, so a retry still restarts the
	// runtime even though the store reports unchanged.
	refreshRestartPending bool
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
	if opts.OperationTimeout <= 0 {
		opts.OperationTimeout = defaultOperationTimeout
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPollInterval
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 15 * time.Second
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
	// Loopback health is deliberately unauthenticated: it exposes no state or
	// token and lets a systemd watchdog / desktop probe detect a wedged Agent
	// without reading the control file.
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/v1/runtime/status", s.auth(s.handleStatus))
	mux.HandleFunc("/v1/runtime/ensure", s.auth(s.handleEnsure))
	mux.HandleFunc("/v1/runtime/start", s.auth(s.handleStart))
	mux.HandleFunc("/v1/runtime/stop", s.auth(s.handleStop))
	mux.HandleFunc("/v1/runtime/restart", s.auth(s.handleRestart))
	mux.HandleFunc("/v1/runtime/refresh-device-id", s.auth(s.handleRefreshDeviceID))
	mux.HandleFunc("/v1/runtime/autostart", s.auth(s.handleAutostart))
	mux.HandleFunc("/v1/runtime/logs", s.auth(s.handleLogs))
	mux.HandleFunc("/v1/runtime/events", s.auth(s.handleEvents))
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"schema":  1,
		"version": s.opts.Version,
		"pid":     os.Getpid(),
	})
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Reject browser cross-site requests even before checking the token.
		// A local host application has a loopback Origin or no Origin at all.
		if origin := r.Header.Get("Origin"); origin != "" && !loopbackOrigin(origin) {
			writeError(w, http.StatusForbidden, "FORBIDDEN_ORIGIN", "cross-origin control requests are not allowed")
			return
		}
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
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next(w, r)
	}
}

func loopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
		return
	}
	// A status probe must not inherit the client's cancellation: a disconnected
	// status request would otherwise be persisted as a lifecycle failure.
	ctx, cancel := s.probeContext()
	defer cancel()
	st, err := s.refresh(ctx)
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
	ctx, cancel := s.operationContext()
	defer cancel()
	st, err := s.ensure(ctx)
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
	ctx, cancel := s.operationContext()
	defer cancel()
	st, err := s.start(ctx)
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
	var req struct {
		CloseWSL bool `json:"close_wsl"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "body must be empty or {\"close_wsl\":true|false}")
		return
	}
	ctx, cancel := s.operationContext()
	defer cancel()
	st, err := s.stop(ctx, req.CloseWSL)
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
	ctx, cancel := s.operationContext()
	defer cancel()
	st, err := s.restart(ctx)
	if err != nil {
		s.operationError(w, err, st)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleRefreshDeviceID previews (GET) or applies (POST) the derived persistent
// device identity. Preview never mutates state; apply skips restart when the
// derived identity is unchanged.
func (s *Server) handleRefreshDeviceID(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.operationContext()
	defer cancel()
	switch r.Method {
	case http.MethodGet:
		changed, st, err := s.previewRefreshDeviceID(ctx)
		if err != nil {
			s.operationError(w, err, st)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"changed": changed})
	case http.MethodPost:
		st, err := s.refreshDeviceID(ctx)
		if err != nil {
			s.operationError(w, err, st)
			return
		}
		writeJSON(w, http.StatusOK, st)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET or POST")
	}
}

// handleAutostart enables or disables boot auto-start without touching a
// running service. The desktop uses it instead of calling systemctl through
// pkexec, so a desktop without a polkit authentication agent can still toggle
// auto-start.
func (s *Server) handleAutostart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil || req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "body must be {\"enabled\":true|false}")
		return
	}
	ctx, cancel := s.operationContext()
	defer cancel()
	st, err := s.setAutostart(ctx, *req.Enabled)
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
	if tail <= 0 {
		tail = 200
	} else if tail > 5000 {
		tail = 5000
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
	case errors.Is(err, errInstallUnsupported):
		code = "INSTALL_UNSUPPORTED"
		status = http.StatusNotImplemented
	case errors.Is(err, errAutostartUnsupported):
		code = "AUTOSTART_UNSUPPORTED"
		status = http.StatusNotImplemented
	case errors.Is(err, errRefreshUnsupported):
		code = "REFRESH_UNSUPPORTED"
		status = http.StatusNotImplemented
	case errors.Is(err, errIncompatible):
		code = "INCOMPATIBLE"
		status = http.StatusConflict
	case errors.Is(err, ErrRebootRequired):
		code = "REBOOT_REQUIRED"
		status = http.StatusConflict
	case errors.Is(err, context.DeadlineExceeded):
		code = "TIMEOUT"
		status = http.StatusGatewayTimeout
	case errors.Is(err, lockfile.ErrBusy):
		code = "BUSY"
		status = http.StatusConflict
	}
	payload := map[string]any{
		"error":  APIError{Code: code, Message: err.Error()},
		"status": st,
	}
	writeJSON(w, status, payload)
}

// operationContext detaches a long mutation from the HTTP request. A client
// that disconnects (or times out) must not kill setup between writing the
// config and enabling the unit, nor abort a service restart halfway.
func (s *Server) operationContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), s.opts.OperationTimeout)
}

// probeContext bounds a read-only status probe independently of the request.
func (s *Server) probeContext() (context.Context, context.CancelFunc) {
	timeout := s.opts.HealthTimeout
	if timeout <= 0 {
		timeout = defaultHealthTimeout
	}
	return context.WithTimeout(context.Background(), timeout)
}

// acquire takes the cross-process mutation lock and returns its release
// function. The in-process opMu is always held by the caller first.
func (s *Server) acquire(ctx context.Context) (func(), error) {
	if s.opts.LockPath == "" {
		return func() {}, nil
	}
	l, err := lockfile.Acquire(ctx, s.opts.LockPath, 2*time.Hour)
	if err != nil {
		return nil, err
	}
	return l.Release, nil
}

func (s *Server) ensure(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	release, err := s.acquire(ctx)
	if err != nil {
		st, _ := s.snapshot()
		return st, err
	}
	defer release()

	st, err := s.refresh(ctx)
	if err != nil {
		return st, err
	}
	if !st.ServiceInstalled {
		if s.opts.Operator == nil {
			return st, errNotInstalled
		}
		if err := s.opts.Operator.Install(ctx, s.reporter(StateInstalling)); err != nil {
			return s.fail(err)
		}
		if st, err = s.refresh(ctx); err != nil {
			return st, err
		}
		if !st.ServiceInstalled {
			return st, errNotInstalled
		}
	}
	if st.State == StateIncompatible {
		return st, errIncompatible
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
	release, err := s.acquire(ctx)
	if err != nil {
		st, _ := s.snapshot()
		return st, err
	}
	defer release()

	st, err := s.refresh(ctx)
	if err != nil {
		return st, err
	}
	if !st.ServiceInstalled {
		return st, errNotInstalled
	}
	if st.State == StateIncompatible {
		return st, errIncompatible
	}
	if st.State == StateReady {
		return st, nil
	}
	if err := s.opts.Adapter.Start(ctx); err != nil {
		return s.fail(err)
	}
	return s.waitFor(ctx, func(st Status) bool { return st.State == StateReady })
}

func (s *Server) stop(ctx context.Context, closeWSL bool) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	release, err := s.acquire(ctx)
	if err != nil {
		st, _ := s.snapshot()
		return st, err
	}
	defer release()

	st, err := s.refresh(ctx)
	if err != nil {
		return st, err
	}
	if !st.ServiceInstalled {
		return st, errNotInstalled
	}
	if st.ServiceActive {
		if err := s.opts.Adapter.Stop(ctx); err != nil {
			return s.fail(err)
		}
		st, err = s.waitFor(ctx, func(st Status) bool { return !st.ServiceActive })
		if err != nil {
			return st, err
		}
	} else {
		// The service is already stopped, but a stop request still ends the
		// keepalive session (Stop is idempotent on the unit).
		if err := s.opts.Adapter.Stop(ctx); err != nil {
			return s.fail(err)
		}
	}
	if closeWSL {
		// Must run after the stopped state is confirmed: any systemctl probe
		// would start the WSL distro again.
		if err := s.opts.Adapter.CloseHost(ctx); err != nil {
			return st, err
		}
	}
	return st, nil
}

func (s *Server) restart(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	release, err := s.acquire(ctx)
	if err != nil {
		st, _ := s.snapshot()
		return st, err
	}
	defer release()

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

// previewRefreshDeviceID asks the setup operator whether the derived identity
// differs from the stored one without mutating the host.
func (s *Server) previewRefreshDeviceID(ctx context.Context) (bool, Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	release, err := s.acquire(ctx)
	if err != nil {
		st, _ := s.snapshot()
		return false, st, err
	}
	defer release()

	st, err := s.refresh(ctx)
	if err != nil {
		return false, st, err
	}
	if !st.ServiceInstalled {
		return false, st, errNotInstalled
	}
	if st.State == StateIncompatible {
		return false, st, errIncompatible
	}
	refresher, ok := s.opts.Operator.(DeviceIDRefresher)
	if !ok || refresher == nil {
		return false, st, errRefreshUnsupported
	}
	changed, err := refresher.PreviewRefreshDeviceID(ctx)
	return changed, st, err
}

// refreshDeviceID explicitly recomputes the persistent identity through the
// setup operator and restarts only the runtime adapter when it changed (no WSL
// distro restart). An unchanged refresh skips the restart entirely.
func (s *Server) refreshDeviceID(ctx context.Context) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	release, err := s.acquire(ctx)
	if err != nil {
		st, _ := s.snapshot()
		return st, err
	}
	defer release()

	st, err := s.refresh(ctx)
	if err != nil {
		return st, err
	}
	if !st.ServiceInstalled {
		return st, errNotInstalled
	}
	if st.State == StateIncompatible {
		return st, errIncompatible
	}
	refresher, ok := s.opts.Operator.(DeviceIDRefresher)
	if !ok || refresher == nil {
		return s.fail(errRefreshUnsupported)
	}
	changed, err := refresher.RefreshDeviceID(ctx, s.reporter(StateStarting))
	if err != nil {
		return s.fail(err)
	}
	s.mu.Lock()
	pendingRestart := s.refreshRestartPending
	s.mu.Unlock()
	if !changed && !pendingRestart {
		return s.refresh(ctx)
	}
	if err := s.opts.Adapter.Restart(ctx); err != nil {
		s.mu.Lock()
		s.refreshRestartPending = true
		s.mu.Unlock()
		return s.fail(err)
	}
	s.mu.Lock()
	s.refreshRestartPending = false
	s.mu.Unlock()
	return s.waitFor(ctx, func(st Status) bool { return st.State == StateReady })
}

// setAutostart toggles boot auto-start only; it never starts or stops the
// service, matching the documented "service state and auto-start are
// independent" contract.
func (s *Server) setAutostart(ctx context.Context, enabled bool) (Status, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	release, err := s.acquire(ctx)
	if err != nil {
		st, _ := s.snapshot()
		return st, err
	}
	defer release()

	if err := s.opts.Adapter.SetAutostart(ctx, enabled); err != nil {
		st, _ := s.snapshot()
		return st, err
	}
	return s.refresh(ctx)
}

func (s *Server) fail(err error) (Status, error) {
	reboot := errors.Is(err, ErrRebootRequired)
	if reboot {
		s.mu.Lock()
		s.rebootRequired = true
		s.mu.Unlock()
	}
	ctx, cancel := s.probeContext()
	defer cancel()
	st, _ := s.refresh(ctx)
	if reboot {
		st.State = StateRebootRequired
		st.Error = ""
	} else {
		st.State = StateFailed
		st.Error = err.Error()
	}
	st.RebootRequired = reboot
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
	runtimeVersion := ""
	if active {
		health, runtimeVersion = s.health(ctx)
	}

	s.mu.Lock()
	progress := s.progress
	reboot := s.rebootRequired
	s.mu.Unlock()

	// A healthy runtime means the required restart has happened (or was never
	// needed); clear the sticky reboot marker.
	if active && health && reboot {
		s.mu.Lock()
		s.rebootRequired = false
		s.mu.Unlock()
		reboot = false
	}

	pairVersion := runtimeVersion
	if pairVersion == "" {
		pairVersion = s.opts.Version
	}

	st := Status{
		Schema:           1,
		Version:          s.opts.Version,
		RuntimeVersion:   runtimeVersion,
		MinCompatible:    s.opts.MinCompatible,
		Compatible:       compatible(pairVersion, s.opts.MinCompatible),
		APIURL:           s.opts.APIURL,
		Service:          s.opts.Service,
		ServiceInstalled: installed,
		ServiceActive:    active,
		Health:           health,
		RebootRequired:   reboot,
		Progress:         progress,
		UpdatedAt:        time.Now().UTC(),
	}
	if enabled, err := s.opts.Adapter.Autostart(ctx); err == nil {
		st.Autostart = &enabled
	}

	switch {
	case reboot:
		st.State = StateRebootRequired
	case ierr != nil:
		st.State = StateFailed
		st.Error = ierr.Error()
	case aerr != nil:
		st.State = StateFailed
		st.Error = aerr.Error()
	case !installed:
		st.State = StateAbsent
	case !st.Compatible:
		st.State = StateIncompatible
		st.Error = "runtime version " + pairVersion + " is below min_compatible " + s.opts.MinCompatible
	case active && health:
		st.State = StateReady
	case active:
		st.State = StateStarting
	default:
		st.State = StateStopped
	}

	return s.setStatus(st), nil
}

func (s *Server) health(ctx context.Context) (bool, string) {
	if s.opts.APIURL == "" {
		return false, ""
	}
	primary := strings.TrimRight(s.opts.APIURL, "/") + "/health"
	if ok, version := probeHealth(ctx, primary, s.opts.APIToken); ok {
		return true, version
	}
	// WSL's localhost relay may publish only one loopback family. Setup already
	// probes both, so the Agent must too or it reports "starting" forever even
	// though the runtime is healthy.
	if alt := alternateLoopbackURL(primary); alt != "" {
		return probeHealth(ctx, alt, s.opts.APIToken)
	}
	return false, ""
}

func probeHealth(ctx context.Context, url, token string) (bool, string) {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return false, ""
	}
	if token != "" {
		req.Header.Set("X-Flashcli-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return false, ""
	}
	var payload struct {
		Version string `json:"version"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload)
	return true, payload.Version
}

// alternateLoopbackURL returns the other loopback family for the same port.
func alternateLoopbackURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		return ""
	}
	switch u.Hostname() {
	case "127.0.0.1":
		u.Host = net.JoinHostPort("::1", port)
	case "::1":
		u.Host = net.JoinHostPort("127.0.0.1", port)
	default:
		return ""
	}
	return u.String()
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
		case ch <- Event{Type: "status", Status: &st}:
		default:
		}
	}
	return st
}

func sameStatus(a, b Status) bool {
	return a.State == b.State &&
		a.Version == b.Version &&
		a.RuntimeVersion == b.RuntimeVersion &&
		a.MinCompatible == b.MinCompatible &&
		a.Compatible == b.Compatible &&
		a.APIURL == b.APIURL &&
		a.Service == b.Service &&
		a.ServiceInstalled == b.ServiceInstalled &&
		a.ServiceActive == b.ServiceActive &&
		a.Health == b.Health &&
		a.RebootRequired == b.RebootRequired &&
		a.Error == b.Error &&
		sameProgress(a.Progress, b.Progress)
}

func sameProgress(a, b *Progress) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Phase == b.Phase && a.Percent == b.Percent && a.Message == b.Message && a.Version == b.Version
}

func compatible(got, min string) bool {
	if strings.TrimSpace(min) == "" {
		return true
	}
	if got == "" || got == "dev" {
		return true
	}
	return version.AtLeast(got, min)
}

// reporter returns a progress callback that publishes state + SSE events.
func (s *Server) reporter(state State) Reporter {
	return func(p Progress) {
		if p.Percent < 0 {
			p.Percent = 0
		}
		if p.Percent > 100 {
			p.Percent = 100
		}
		if p.Phase == "" {
			p.Phase = PhaseInstall
		}
		s.setProgress(p)
		st, _ := s.snapshot()
		st.State = state
		st.Error = ""
		if p.Phase == PhaseFailed {
			st.State = StateFailed
			st.Error = p.Message
		}
		st.Progress = &p
		s.setStatus(st)
	}
}

func (s *Server) snapshot() (Status, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, true
}

func (s *Server) setProgress(p Progress) {
	s.mu.Lock()
	s.progressSeq++
	p.Schema = 1
	p.Seq = s.progressSeq
	p.UpdatedAt = time.Now().UTC()
	stored := p
	s.progress = &stored
	for ch := range s.subscribers {
		select {
		case ch <- Event{Type: "progress", Progress: &stored}:
		default:
		}
	}
	s.mu.Unlock()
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

	probeCtx, probeCancel := s.probeContext()
	if st, err := s.refresh(probeCtx); err == nil {
		initial = st
	}
	probeCancel()
	writeSSE(w, flusher, Event{Type: "status", Status: &initial})

	ticker := time.NewTicker(s.opts.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			writeSSE(w, flusher, ev)
		case <-ticker.C:
			// Heartbeats are real events (not SSE comments) so clients can
			// detect a dead Agent without parsing keepalive text.
			st, _ := s.snapshot()
			writeSSE(w, flusher, Event{Type: "heartbeat", Status: &st})
		}
	}
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, ev Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	switch {
	case ev.Progress != nil && ev.Progress.Seq > 0:
		fmt.Fprintf(w, "id: %d\n", ev.Progress.Seq)
	case ev.Status != nil && ev.Status.Seq > 0:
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
