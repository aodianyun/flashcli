package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiagnosticsTraceCatalogResourceInferenceAndJobs(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blob, _ := io.ReadAll(r.Body)
		if strings.Contains(string(blob), "upstream-fail") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"message":"boom"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"child","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	defer child.Close()

	refStr := "flashcli-bundle/demo:1.0.0"
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	launcher := &gatewayLauncher{endpoint: child.URL}
	s := gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, gpuManifest(t)))
	h := s.Handler()

	// Catalog timeout: the resolver records a catalog diagnostic correlated by request_id.
	s.Catalog = &resolverCatalog{err: context.DeadlineExceeded}
	rec, _ := analyticsCall(t, h, http.MethodPost, "/v1/chat/completions",
		`{"model":"acme/timeout","messages":[{"role":"user","content":"hello"}]}`,
		map[string]string{"X-Request-Id": "req-catalog-timeout"})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("catalog timeout status = %d: %s", rec.Code, rec.Body.String())
	}
	s.Catalog = identityCatalog{}

	// Inference failure: upstream 500 is recorded with request_id and status.
	rec, _ = analyticsCall(t, h, http.MethodPost, "/v1/chat/completions",
		`{"model":"`+refStr+`","messages":[{"role":"user","content":"upstream-fail"}]}`,
		map[string]string{"X-Request-Id": "req-upstream-fail"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("upstream failure status = %d: %s", rec.Code, rec.Body.String())
	}

	// Resource shortage: a model that cannot fit the inventory is traced as a resource event.
	big := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 65536})
	sRes := gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, big))
	hRes := sRes.Handler()
	rec, _ = analyticsCall(t, hRes, http.MethodPost, "/v1/chat/completions",
		`{"model":"`+refStr+`","messages":[{"role":"user","content":"need gpu"}]}`,
		map[string]string{"X-Request-Id": "req-resource"})
	if rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusConflict {
		t.Fatalf("resource shortage status = %d: %s", rec.Code, rec.Body.String())
	}

	// Job events are recorded with job_id and redacted error text.
	job := s.Jobs.Start(t.Context(), "preload", refStr, func(context.Context, func(string, string)) error {
		return errors.New("download failed for /home/alice/.flashcli token=abc123")
	})
	if state := waitJobState(t, s.Jobs, job.ID); state != "failed" {
		t.Fatalf("job state = %s", state)
	}

	eventsFor := func(base, query string) []any {
		t.Helper()
		rec, body := analyticsCall(t, h, http.MethodGet, base+"?"+query, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s?%s = %d: %s", base, query, rec.Code, rec.Body.String())
		}
		items, _ := body["events"].([]any)
		return items
	}

	catalogEvents := eventsFor("/api/v1/diagnostics/events", "request_id=req-catalog-timeout&kind=catalog&event=catalog_timeout")
	if len(catalogEvents) != 1 {
		t.Fatalf("catalog events = %v", catalogEvents)
	}
	ce := catalogEvents[0].(map[string]any)
	if ce["request_id"] != "req-catalog-timeout" || ce["model"] != "acme/timeout" {
		t.Fatalf("catalog event identity = %v", ce)
	}

	inferEvents := eventsFor("/api/v1/diagnostics/events", "request_id=req-upstream-fail&kind=inference&event=inference_failed")
	if len(inferEvents) != 1 {
		t.Fatalf("inference events = %v", inferEvents)
	}
	ie := inferEvents[0].(map[string]any)
	details, _ := ie["details"].(map[string]any)
	if details["upstream_status"] != float64(500) {
		t.Fatalf("inference event details = %v", ie)
	}

	rec, resBody := analyticsCall(t, hRes, http.MethodGet,
		"/api/v1/diagnostics/events?request_id=req-resource&kind=resource&event=resource_shortage", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resource events = %d: %s", rec.Code, rec.Body.String())
	}
	resEvents, _ := resBody["events"].([]any)
	if len(resEvents) != 1 {
		t.Fatalf("resource events = %v", resEvents)
	}

	jobEvents := eventsFor("/api/v1/diagnostics/events", "job_id="+job.ID)
	if len(jobEvents) < 2 {
		t.Fatalf("job events = %v", jobEvents)
	}
	raw := ""
	for _, item := range jobEvents {
		ev := item.(map[string]any)
		if ev["job_id"] != job.ID {
			t.Fatalf("job event mismatch: %v", ev)
		}
		msg, _ := ev["message"].(string)
		raw += msg
	}
	if strings.Contains(raw, "/home/alice") || strings.Contains(raw, "token=abc123") {
		t.Fatalf("job events not redacted: %q", raw)
	}

	// Model filter selects the model's events and pagination metadata is present.
	rec, body := analyticsCall(t, h, http.MethodGet,
		"/api/v1/diagnostics/events?model="+refStr+"&limit=1&offset=0", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("model events = %d: %s", rec.Code, rec.Body.String())
	}
	if body["limit"] != float64(1) || body["offset"] != float64(0) || body["total"].(float64) < 1 {
		t.Fatalf("events pagination = %s", rec.Body.String())
	}
	if items, _ := body["events"].([]any); len(items) != 1 {
		t.Fatalf("limit=1 returned %d events", len(items))
	}
	for _, bad := range []string{"limit=0", "limit=501", "limit=x", "offset=-1", "since=yesterday"} {
		rec, _ := analyticsCall(t, h, http.MethodGet, "/api/v1/diagnostics/events?"+bad, "", nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, rec.Code)
		}
	}
}

func TestDiagnosticsReportRedactionAndPermissions(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	token := "diag-secret-token"
	s := newPolicyTestServer(t, func(context.Context) DeviceInventory { return singleGPUInventory(8 << 30) },
		placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 1024}))
	s.Token = token
	h := s.Handler()

	// Unauthorized diagnostic calls follow the standard token policy.
	rec, _ := analyticsCall(t, h, http.MethodGet, "/api/v1/diagnostics/report", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized report = %d, want 401", rec.Code)
	}
	auth := map[string]string{"Authorization": "Bearer " + token}

	s.recordDiagnostic(DiagnosticEvent{
		Level: "error", Kind: "inference", Event: "redaction_check",
		RequestID: "req-redact", JobID: "preload-1", Model: "xym/demo:1.0.0",
		Message: "upstream failed Authorization: Bearer topsecret123 token=abc123 " +
			"home /home/alice/.flashcli device_id=dev-999 /devices/dev-999 C:\\Users\\Alice\\model",
		Details: map[string]any{
			"authorization": "Bearer detail-token",
			"api_key":       "key-secret-1",
			"device_uuid":   "uuid-secret-2",
			"content":       "private conversation body",
			"messages":      []any{map[string]any{"content": "secret message"}},
			"path":          "/Users/bob/models",
		},
	})

	rec, body := analyticsCall(t, h, http.MethodGet, "/api/v1/diagnostics/report?request_id=req-redact", "", auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("report = %d: %s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	for _, leak := range []string{token, "topsecret123", "abc123", "detail-token", "key-secret-1", "uuid-secret-2",
		"private conversation body", "secret message", "/home/alice", "/Users/bob", "C:\\\\Users\\\\Alice", "dev-999"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("report leaked %q: %s", leak, raw)
		}
	}
	if strings.Contains(raw, "recent_logs") {
		t.Fatalf("report must not include raw logs: %s", raw)
	}
	redaction, _ := body["redaction"].(map[string]any)
	if redaction["applied"] != true {
		t.Fatalf("redaction metadata = %v", redaction)
	}
	events, _ := body["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("report events = %v", body)
	}
	ev := events[0].(map[string]any)
	msg, _ := ev["message"].(string)
	if !strings.Contains(msg, "<path>") || !strings.Contains(msg, "device_id=redacted") || !strings.Contains(msg, "Authorization=***") {
		t.Fatalf("redacted message = %q", msg)
	}
	details, _ := ev["details"].(map[string]any)
	for _, key := range []string{"authorization", "api_key", "device_uuid", "content", "messages"} {
		if details[key] != "***" {
			t.Fatalf("detail %s not redacted = %v", key, details[key])
		}
	}
	if p, _ := details["path"].(string); p != "<path>" {
		t.Fatalf("detail path = %q", p)
	}

	// The events endpoint applies the same redaction.
	rec, _ = analyticsCall(t, h, http.MethodGet, "/api/v1/diagnostics/events?request_id=req-redact", "", auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("events = %d: %s", rec.Code, rec.Body.String())
	}
	for _, leak := range []string{"topsecret123", "abc123", "detail-token", "private conversation body", "/home/alice", "dev-999"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Fatalf("events leaked %q: %s", leak, rec.Body.String())
		}
	}

	perms, _ := body["permissions"].(map[string]any)
	if perms["auth_enabled"] != true || perms["token_required"] != true {
		t.Fatalf("permissions = %v", perms)
	}
	loopback, _ := perms["loopback_only"].([]any)
	if len(loopback) == 0 {
		t.Fatalf("permissions missing loopback_only: %v", perms)
	}
	notes, _ := perms["notes"].([]any)
	if len(notes) == 0 {
		t.Fatalf("permissions missing notes: %v", perms)
	}
	serverInfo, _ := body["server"].(map[string]any)
	if serverInfo["auth_enabled"] != true || serverInfo["job_retention_s"] == nil || serverInfo["job_retention_s"].(float64) <= 0 {
		t.Fatalf("server info = %v", serverInfo)
	}
	if body["total_events"] != float64(1) || body["generated_at"] == "" {
		t.Fatalf("report metadata = %v", body)
	}
}
