package server

import (
	"errors"
	"net/http"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/version"
)

const diagnosticEventLimit = 2000

// DiagnosticEvent is one structured, redacted server-side diagnostic record.
// Events are filterable by request_id, job_id, model, kind, event and level.
type DiagnosticEvent struct {
	ID        string         `json:"id"`
	Time      string         `json:"time"`
	Level     string         `json:"level"`
	Kind      string         `json:"kind"`
	Event     string         `json:"event"`
	RequestID string         `json:"request_id,omitempty"`
	JobID     string         `json:"job_id,omitempty"`
	Model     string         `json:"model,omitempty"`
	Message   string         `json:"message,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

// DiagnosticFilter selects events from the in-memory diagnostic ring.
type DiagnosticFilter struct {
	RequestID string
	JobID     string
	Model     string
	Kind      string
	Event     string
	Level     string
	Since     time.Time
	Limit     int
	Offset    int
}

type diagnosticStore struct {
	mu     sync.Mutex
	seq    int
	events []DiagnosticEvent
	max    int
}

func newDiagnosticStore() *diagnosticStore {
	return &diagnosticStore{max: diagnosticEventLimit}
}

func (d *diagnosticStore) record(ev DiagnosticEvent) DiagnosticEvent {
	if d == nil {
		return ev
	}
	if ev.Level == "" {
		ev.Level = "info"
	}
	if ev.Kind == "" {
		ev.Kind = "server"
	}
	if ev.Event == "" {
		ev.Event = "event"
	}
	ev.Message = redactDiagnosticString(ev.Message)
	if len(ev.Details) > 0 {
		ev.Details = redactDiagnosticDetails(ev.Details)
	}
	d.mu.Lock()
	d.seq++
	ev.ID = "diag-" + strconv.Itoa(d.seq)
	if ev.Time == "" {
		ev.Time = time.Now().UTC().Format(time.RFC3339Nano)
	}
	d.events = append(d.events, ev)
	if len(d.events) > d.max {
		d.events = append([]DiagnosticEvent(nil), d.events[len(d.events)-d.max:]...)
	}
	d.mu.Unlock()
	return ev
}

func (d *diagnosticStore) list(filter DiagnosticFilter) ([]DiagnosticEvent, int) {
	if d == nil {
		return []DiagnosticEvent{}, 0
	}
	if filter.Limit <= 0 {
		filter.Limit = 100
	}
	if filter.Limit > 500 {
		filter.Limit = 500
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	d.mu.Lock()
	matches := make([]DiagnosticEvent, 0, len(d.events))
	for _, ev := range d.events {
		if filter.RequestID != "" && ev.RequestID != filter.RequestID {
			continue
		}
		if filter.JobID != "" && ev.JobID != filter.JobID {
			continue
		}
		if filter.Model != "" && ev.Model != filter.Model {
			continue
		}
		if filter.Kind != "" && ev.Kind != filter.Kind {
			continue
		}
		if filter.Event != "" && ev.Event != filter.Event {
			continue
		}
		if filter.Level != "" && ev.Level != filter.Level {
			continue
		}
		if !filter.Since.IsZero() {
			if at, err := time.Parse(time.RFC3339Nano, ev.Time); err == nil && at.Before(filter.Since) {
				continue
			}
		}
		matches = append(matches, ev)
	}
	d.mu.Unlock()
	// Newest first so lists/reports show the latest failure immediately.
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].ID > matches[j].ID })
	// IDs are not lexicographically ordered (diag-10 < diag-2); re-sort by time
	// and sequence using the numeric suffix.
	sort.SliceStable(matches, func(i, j int) bool {
		return diagSeq(matches[i].ID) > diagSeq(matches[j].ID)
	})
	total := len(matches)
	start := filter.Offset
	if start > total {
		start = total
	}
	end := start + filter.Limit
	if end > total {
		end = total
	}
	return matches[start:end], total
}

func diagSeq(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "diag-"))
	return n
}

var (
	diagHomePathRe  = regexp.MustCompile(`(?i)(?:/home/[^\s"']+|/Users/[^\s"']+|/root[^\s"']*|[A-Za-z]:\\+Users\\+[^\\\s"']+(?:\\[^\s"']*)*)`)
	diagTildePathRe = regexp.MustCompile(`~[A-Za-z0-9._-]*(?:/[^\s"']*)?`)
	diagBearerRe    = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	diagSecretRe    = regexp.MustCompile(`(?i)\b(authorization|api[_-]?key|access_token|token|password|secret|license_code|cookie)\s*[:=]\s*[^\s,;}"']+`)
	diagDeviceRe    = regexp.MustCompile(`(?i)\bdevices?[/=:][^\s,;}"']+`)
	diagDeviceIDRe  = regexp.MustCompile(`(?i)\bdevice[_-]?(?:id|uuid)\s*[:=]\s*[^\s,;}"']+`)
)

// redactDiagnosticString removes credentials, user home paths, and device
// identifiers from a user-facing diagnostic string.
func redactDiagnosticString(s string) string {
	if s == "" {
		return s
	}
	out := diagBearerRe.ReplaceAllString(s, "Bearer ***")
	out = diagSecretRe.ReplaceAllString(out, "${1}=***")
	out = diagDeviceIDRe.ReplaceAllString(out, "device_id=redacted")
	out = diagDeviceRe.ReplaceAllString(out, "devices/redacted")
	out = diagHomePathRe.ReplaceAllString(out, "<path>")
	out = diagTildePathRe.ReplaceAllString(out, "<path>")
	if len(out) > 1000 {
		out = out[:1000] + "…"
	}
	return out
}

func sensitiveDiagnosticKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	switch lower {
	case "authorization", "api_key", "apikey", "token", "access_token", "password", "secret",
		"license_code", "cookie", "device_id", "deviceid", "device_uuid", "deviceuuid",
		"uuid", "serial", "hardware_serial", "host_uuid", "smbios_uuid",
		"content", "prompt", "messages", "body", "request_body", "response_body",
		"conversation", "input", "output":
		return true
	}
	return strings.Contains(lower, "device_id") || strings.Contains(lower, "device_uuid") ||
		strings.Contains(lower, "secret") || strings.Contains(lower, "password")
}

func redactDiagnosticDetails(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		if sensitiveDiagnosticKey(key) {
			out[key] = "***"
			continue
		}
		out[key] = redactDiagnosticValue(value)
	}
	return out
}

func redactDiagnosticValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return redactDiagnosticDetails(v)
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, redactDiagnosticValue(item))
		}
		return out
	case string:
		return redactDiagnosticString(v)
	default:
		return v
	}
}

func (s *Server) diagnostics() *diagnosticStore {
	s.diagMu.Lock()
	defer s.diagMu.Unlock()
	if s.diagStore == nil {
		s.diagStore = newDiagnosticStore()
	}
	return s.diagStore
}

// recordDiagnostic appends a structured diagnostic event to the local ring.
func (s *Server) recordDiagnostic(ev DiagnosticEvent) {
	s.diagnostics().record(ev)
}

func requestIDFromHeader(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get("X-Request-Id"))
}

// recordGatewayDiagnostic classifies a gateway admission/proxy failure into a
// structured diagnostic event. It never includes request/response bodies.
func (s *Server) recordGatewayDiagnostic(r *http.Request, model, capability string, fail *gatewayFailure) {
	if fail == nil {
		return
	}
	level := "warning"
	kind := "inference"
	event := "inference_rejected"
	switch fail.Code {
	case "no_placement":
		kind, event, level = "resource", "resource_shortage", "error"
	case "model_starting", "queue_full":
		kind, event, level = "resource", "inference_deferred", "warning"
	case "model_preparing":
		kind, event, level = "resource", "inference_deferred", "info"
	case "model_restricted", "method_restricted":
		kind, event, level = "permission", "permission_denied", "warning"
	case "catalog_unavailable":
		kind, event, level = "catalog", "catalog_unavailable", "error"
	case "client_closed":
		kind, event, level = "inference", "client_closed", "info"
	case "model_not_found":
		kind, event, level = "inference", "model_not_found", "warning"
	}
	details := map[string]any{"http_status": fail.Status, "code": fail.Code}
	if capability != "" {
		details["capability"] = capability
	}
	if fail.Retry > 0 {
		details["retry_after_seconds"] = fail.Retry
	}
	if fail.JobID != "" {
		details["preload_job_id"] = fail.JobID
	}
	reqID := requestIDFromHeader(r)
	if reqID == "" {
		reqID = schedulerRequestID(r.Context())
	}
	s.recordDiagnostic(DiagnosticEvent{
		Level: level, Kind: kind, Event: event,
		RequestID: reqID, JobID: fail.JobID, Model: model,
		Message: fail.Message, Details: details,
	})
}

// bindJobDiagnostics wires job start/finish notifications into structured
// diagnostics so events can be filtered by job_id.
func (s *Server) bindJobDiagnostics() {
	if s.Jobs == nil {
		return
	}
	s.Jobs.SetObserver(func(job *Job) {
		level := "info"
		event := "job_started"
		switch job.State {
		case "failed":
			level, event = "error", "job_failed"
		case "canceled":
			level, event = "warning", "job_canceled"
		case "done":
			level, event = "info", "job_done"
		}
		message := job.Error
		if message == "" && job.State == "running" {
			message = job.Type + " job started"
		}
		details := map[string]any{
			"type":            job.Type,
			"state":           job.State,
			"retryable":       job.Retryable,
			"error_code":      job.ErrorCode,
			"source":          job.Source,
			"total_bytes":     job.TotalBytes,
			"completed_bytes": job.CompletedBytes,
		}
		s.recordDiagnostic(DiagnosticEvent{
			Level: level, Kind: "job", Event: event,
			JobID: job.ID, Model: job.Model, Message: message, Details: details,
		})
	})
}

func parseDiagnosticFilter(r *http.Request) (DiagnosticFilter, error) {
	q := r.URL.Query()
	filter := DiagnosticFilter{
		RequestID: strings.TrimSpace(q.Get("request_id")),
		JobID:     strings.TrimSpace(q.Get("job_id")),
		Model:     strings.TrimSpace(q.Get("model")),
		Kind:      strings.TrimSpace(q.Get("kind")),
		Event:     strings.TrimSpace(q.Get("event")),
		Level:     strings.TrimSpace(q.Get("level")),
		Limit:     100,
	}
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			return filter, errors.New("limit must be an integer between 1 and 500")
		}
		filter.Limit = n
	}
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return filter, errors.New("offset must be a non-negative integer")
		}
		filter.Offset = n
	}
	if raw := strings.TrimSpace(q.Get("since")); raw != "" {
		if unix, err := strconv.ParseInt(raw, 10, 64); err == nil {
			filter.Since = time.Unix(unix, 0)
		} else if at, err := time.Parse(time.RFC3339, raw); err == nil {
			filter.Since = at
		} else if at, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			filter.Since = at
		} else {
			return filter, errors.New("since must be a unix timestamp or RFC3339 time")
		}
	}
	return filter, nil
}

func (s *Server) diagnosticEvents(w http.ResponseWriter, r *http.Request) {
	filter, err := parseDiagnosticFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	events, total := s.diagnostics().list(filter)
	writeJSON(w, http.StatusOK, map[string]any{
		"events": events,
		"total":  total,
		"limit":  filter.Limit,
		"offset": filter.Offset,
	})
}

type diagnosticPermissions struct {
	AuthEnabled      bool     `json:"auth_enabled"`
	TokenRequired    bool     `json:"token_required"`
	AuthHeaders      []string `json:"auth_headers"`
	GatewayAccess    string   `json:"gateway_access"`
	ManagementAccess string   `json:"management_access"`
	LocalOnly        []string `json:"loopback_only"`
	Notes            []string `json:"notes"`
}

func (s *Server) diagnosticPermissionInfo() diagnosticPermissions {
	auth := s.authEnabled()
	management := "Local console/desktop and administrators calling /api/v1/*."
	if s.ManagementAuth {
		management = "Requires a 24-hour session token from POST /api/v1/auth/login (single built-in account); missing or invalid tokens return 403."
	}
	return diagnosticPermissions{
		AuthEnabled:      auth,
		TokenRequired:    auth,
		AuthHeaders:      []string{"Authorization: Bearer <token>", "X-Flashcli-Token: <token>"},
		GatewayAccess:    "Clients calling /v1/* inference endpoints; no login session is required (the optional static --token applies).",
		ManagementAccess: management,
		LocalOnly: []string{
			"GET /api/v1/device-info",
			"GET /api/v1/access/capabilities",
			"POST /api/v1/access/check",
		},
		Notes: []string{
			"With login auth, every /api/v1/* route except POST /api/v1/auth/login needs a session token (403 otherwise); /v1/* AI routes only need the static --token when one is configured; /health, /docs, /openapi.yaml, /ui/* and /console/* stay unauthenticated.",
			"/api/v1/ws accepts ?token= for browser WebSocket clients when token auth is enabled.",
			"The loopback-only routes reject non-loopback peers even when token auth is enabled.",
			"This diagnostic report follows the same token policy as /api/v1/* and redacts credentials, conversation bodies, user paths and device unique identifiers.",
		},
	}
}

type diagnosticReport struct {
	GeneratedAt string                `json:"generated_at"`
	Server      map[string]any        `json:"server"`
	Permissions diagnosticPermissions `json:"permissions"`
	Counts      map[string]int        `json:"counts"`
	TotalEvents int                   `json:"total_events"`
	Events      []DiagnosticEvent     `json:"events"`
	Jobs        []*Job                `json:"jobs"`
	Redaction   map[string]any        `json:"redaction"`
}

// diagnosticReport builds a shareable, redacted diagnostic bundle: structured
// events (filterable), recent job summaries and the permission explanation. Credentials, conversation bodies, user paths and
// device unique identifiers are excluded/redacted.
func (s *Server) diagnosticReport(w http.ResponseWriter, r *http.Request) {
	filter, err := parseDiagnosticFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if filter.Limit > 200 {
		filter.Limit = 200
	}
	events, total := s.diagnostics().list(filter)
	counts := map[string]int{}
	byKind := map[string]int{}
	byLevel := map[string]int{}
	for _, ev := range events {
		byKind[ev.Kind]++
		byLevel[ev.Level]++
	}
	counts["total"] = total
	for k, v := range byKind {
		counts["kind:"+k] = v
	}
	for k, v := range byLevel {
		counts["level:"+k] = v
	}
	var jobs []*Job
	if s.Jobs != nil {
		list := s.Jobs.List(JobFilter{Limit: 50})
		jobs = list.Jobs
		for i := range jobs {
			jobs[i].Error = redactDiagnosticString(jobs[i].Error)
		}
	}
	if jobs == nil {
		jobs = []*Job{}
	}
	writeJSON(w, http.StatusOK, diagnosticReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Server: map[string]any{
			"version":         version.Version,
			"os":              runtime.GOOS,
			"arch":            runtime.GOARCH,
			"auth_enabled":    s.authEnabled(),
			"started_at":      s.Started.UTC().Format(time.RFC3339),
			"job_retention_s": s.jobRetentionSeconds(),
		},
		Permissions: s.diagnosticPermissionInfo(),
		Counts:      counts,
		TotalEvents: total,
		Events:      events,
		Jobs:        jobs,
		Redaction: map[string]any{
			"applied": true,
			"excluded": []string{
				"credentials and tokens",
				"conversation and request/response bodies",
				"user and home paths",
				"device unique identifiers",
			},
		},
	})
}

func (s *Server) jobRetentionSeconds() int64 {
	if s.Jobs == nil {
		return int64(defaultJobRetention / time.Second)
	}
	return s.Jobs.RetentionSeconds()
}
