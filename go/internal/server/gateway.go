package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/modelview"
)

// OpenAIModel is one entry in an OpenAI `GET /v1/models` response.
type OpenAIModel struct {
	ID           string            `json:"id"`
	Object       string            `json:"object"`
	Created      int64             `json:"created"`
	OwnedBy      string            `json:"owned_by"`
	Capabilities []string          `json:"capabilities,omitempty"`
	Access       ModelAccess       `json:"access"`
	Adaptation   ModelAdaptation   `json:"adaptation"`
	Availability ModelAvailability `json:"availability"`
}

// modelOwner is the OpenAI `owned_by` value for models served by this host.
const modelOwner = "flashcli"

const (
	// gatewayMaxBody bounds JSON request/response bodies.
	gatewayMaxBody = 32 << 20
	// defaultGatewayMaxUpload bounds multipart audio/image/video uploads.
	defaultGatewayMaxUpload = 256 << 20
)

// gatewayRoute describes one public gateway route.
type gatewayRoute struct {
	Capability string
	Upstream   string
}

// gatewayJSONRoutes accept JSON bodies (some return binary media).
var gatewayJSONRoutes = map[string]gatewayRoute{
	"/v1/chat/completions":      {"openai.chat", "/v1/chat/completions"},
	"/v1/completions":           {"openai.completions", "/v1/completions"},
	"/v1/responses":             {"openai.responses", "/v1/responses"},
	"/v1/embeddings":            {"openai.embeddings", "/v1/embeddings"},
	"/v1/moderations":           {"openai.moderations", "/v1/moderations"},
	"/v1/audio/speech":          {"openai.audio.speech", "/v1/audio/speech"},
	"/v1/images/generations":    {"openai.images.generations", "/v1/images/generations"},
	"/v1/messages":              {"anthropic.messages", "/v1/messages"},
	"/v1/messages/count_tokens": {"anthropic.count_tokens", "/v1/messages/count_tokens"},
}

// gatewayMultipartRoutes accept multipart/form-data (model + media parts).
var gatewayMultipartRoutes = map[string]gatewayRoute{
	"/v1/audio/transcriptions": {"openai.audio.transcriptions", "/v1/audio/transcriptions"},
	"/v1/audio/translations":   {"openai.audio.translations", "/v1/audio/translations"},
	"/v1/images/edits":         {"openai.images.edits", "/v1/images/edits"},
	"/v1/images/variations":    {"openai.images.variations", "/v1/images/variations"},
	"/v1/videos":               {"openai.videos", "/v1/videos"},
	"/v1/audios":               {"openai.audios", "/v1/audios"},
	"/v1/music":                {"openai.music", "/v1/music"},
}

// gatewayJobCollections are the OpenAI-style asynchronous job APIs. Each one
// owns POST/GET <path>, GET/DELETE <path>/{id}, and GET <path>/{id}/content;
// the create route is also a gatewayMultipartRoutes entry (JSON or multipart).
// The query routes select the model with ?model= because they have no body.
var gatewayJobCollections = map[string]string{
	"/v1/videos": "openai.videos",
	"/v1/audios": "openai.audios",
	"/v1/music":  "openai.music",
}

// gatewayJSONHandler builds the handler for one JSON gateway route.
func (s *Server) gatewayJSONHandler(capability, upstream string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.serveGateway(w, r, capability, upstream)
	}
}

// gatewayMultipartHandler builds the handler for one multipart gateway route.
// Job create routes (/v1/videos, /v1/audios, /v1/music) also accept JSON and
// delegate to the JSON path.
func (s *Server) gatewayMultipartHandler(capability, upstream string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType == "application/json" {
			s.serveGateway(w, r, capability, upstream)
			return
		}
		s.serveMultipart(w, r, capability, upstream)
	}
}

// gatewayModels serves GET /v1/models for the OpenAI gateway. It lists the
// models whose assets are locally available (preloaded or resident), using the
// OpenAI list shape. FlashHub catalog browsing stays on the management API
// (/api/v1/catalog). An Anthropic client (anthropic-version header) gets the
// Anthropic list shape instead.
func (s *Server) gatewayModels(w http.ResponseWriter, r *http.Request) {
	entries := s.gatewayModelEntries(r.Context())
	if r.Header.Get("anthropic-version") != "" {
		writeAnthropicModelList(w, r, entries)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": entries})
}

// gatewayModel serves GET /v1/models/{id} from the same registry as the list
// endpoint. Ids contain slashes, so the route uses a trailing wildcard. A valid
// upstream model id that is not listed yet is resolved through the catalog.
func (s *Server) gatewayModel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	for _, m := range s.gatewayModelEntries(r.Context()) {
		if m.ID != id {
			continue
		}
		if r.Header.Get("anthropic-version") != "" {
			writeJSON(w, http.StatusOK, anthropicModel(m))
			return
		}
		writeJSON(w, http.StatusOK, m)
		return
	}
	// A valid model id may not be in the cached list yet. Resolve it through the
	// catalog; the resolver accepts model ids only, so a raw bundle ref that has
	// no catalog entry still ends as 404.
	if resolved, fail := s.resolveModel(r.Context(), id, r.Header.Get("X-Flashcli-Repo"), r.Header.Get("X-Flashcli-Version")); fail == nil {
		m := OpenAIModel{ID: id, Object: "model", Created: time.Now().Unix(), OwnedBy: modelOwner}
		inv := s.placementInventory(r.Context())
		m.Access, m.Adaptation, m.Availability = s.modelMetadata(r.Context(), resolved.Ref, modelview.Model{}, false, nil, inv)
		if r.Header.Get("anthropic-version") != "" {
			writeJSON(w, http.StatusOK, anthropicModel(m))
			return
		}
		writeJSON(w, http.StatusOK, m)
		return
	} else if fail.Code != "model_not_found" && fail.Code != "invalid_model" {
		fail.write(w)
		return
	}
	if r.Header.Get("anthropic-version") != "" {
		writeAnthropicError(w, http.StatusNotFound, "not_found_error", "model not found")
		return
	}
	writeGatewayError(w, http.StatusNotFound, "model_not_found", "invalid_request_error", "model not found", id, "", 0)
}

// gatewayModelEntries builds the local model list shared by the list and detail
// endpoints.
func (s *Server) gatewayModelEntries(ctx context.Context) []OpenAIModel {
	now := time.Now().Unix()
	seen := map[string]bool{}
	data := make([]OpenAIModel, 0)
	refByID := map[string]string{}
	modelByID := map[string]modelview.Model{}
	haveModel := map[string]bool{}
	add := func(id string, created int64, capabilities []string, ref string, m modelview.Model, have bool) {
		if id == "" {
			return
		}
		if ref != "" {
			refByID[id] = ref
		}
		if have {
			modelByID[id] = m
			haveModel[id] = true
		}
		if seen[id] {
			return
		}
		seen[id] = true
		if created == 0 {
			created = now
		}
		data = append(data, OpenAIModel{
			ID: id, Object: "model", Created: created, OwnedBy: modelOwner,
			Capabilities: append([]string(nil), capabilities...),
		})
	}

	if s.Manager != nil {
		for _, inst := range s.Manager.List() {
			add(inst.Model, inst.LoadedAt.Unix(), inst.Capabilities, inst.Ref, modelview.Model{}, false)
		}
	}
	var sourceModels []modelview.Model
	if s.Source != nil {
		if models, err := s.Source.Models(ctx); err == nil {
			sourceModels = models
		}
	}
	sourceByID := map[string]modelview.Model{}
	sourceRefByID := map[string]string{}
	for _, m := range sourceModels {
		id := modelview.PublicModelID(m)
		if id != "" {
			if _, ok := sourceByID[id]; !ok {
				sourceByID[id] = m
				sourceRefByID[id] = m.Ref
			}
		}
	}
	states := s.preloads().snapshot()
	for _, m := range sourceModels {
		state := ""
		if e, ok := states[m.Ref]; ok {
			state = e.State
		}
		if !preloadedAssets(m) && state != preloadReady {
			continue
		}
		id := modelview.PublicModelID(m)
		add(id, 0, m.Capabilities, m.Ref, m, true)
	}
	// An explicit preload can succeed before the cache walker sees the marker
	// (and tests use a fake puller); report the recorded intent too.
	for refStr, e := range states {
		if e.State == preloadReady || e.State == preloadLoading || e.State == preloadUnloading {
			modelID := e.Model
			if modelID == "" {
				modelID = modelview.PublicModelID(modelview.Model{Ref: refStr})
			}
			if m, ok := sourceByID[modelID]; ok {
				add(modelID, 0, m.Capabilities, refStr, m, true)
			} else {
				add(modelID, 0, nil, refStr, modelview.Model{}, false)
			}
		}
	}
	if s.Catalog != nil {
		deviceID := s.deviceQueryID(ctx)
		for page := 1; page <= 20; page++ {
			models, total, _, err := s.Catalog.ListModels(ctx, deviceID, "", 0, "", page, 100)
			if err != nil {
				break
			}
			for _, model := range models {
				id := strings.TrimSpace(model.ModelName)
				if id == "" && model.Organization.Name != "" && model.Name != "" {
					id = model.Organization.Name + "/" + model.Name
				}
				add(id, 0, nil, refByID[id], modelByID[id], haveModel[id])
			}
			if len(models) < 100 || page*100 >= total {
				break
			}
		}
	}
	sort.Slice(data, func(i, j int) bool { return data[i].ID < data[j].ID })
	var inv DeviceInventory
	if len(data) > 0 {
		inv = s.placementInventory(ctx)
	}
	for i := range data {
		ref := refByID[data[i].ID]
		m := modelByID[data[i].ID]
		data[i].Access, data[i].Adaptation, data[i].Availability =
			s.modelMetadata(ctx, ref, m, haveModel[data[i].ID], data[i].Capabilities, inv)
	}
	return data
}

func anthropicModel(m OpenAIModel) map[string]any {
	created := m.Created
	if created == 0 {
		created = time.Now().Unix()
	}
	return map[string]any{
		"type": "model", "id": m.ID, "display_name": m.ID,
		"created_at": time.Unix(created, 0).UTC().Format(time.RFC3339),
		"access":     m.Access, "adaptation": m.Adaptation, "availability": m.Availability,
	}
}

// writeAnthropicModelList implements the Anthropic list shape and cursor
// pagination. The gateway registry is small, so an unknown cursor returns an
// empty page instead of an error.
func writeAnthropicModelList(w http.ResponseWriter, r *http.Request, entries []OpenAIModel) {
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1000 {
			writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error",
				"limit must be an integer between 1 and 1000")
			return
		}
		limit = n
	}

	start, end := 0, len(entries)
	before := false
	switch {
	case r.URL.Query().Get("after_id") != "":
		if idx := modelIndex(entries, r.URL.Query().Get("after_id")); idx >= 0 {
			start = idx + 1
		} else {
			start, end = 0, 0
		}
	case r.URL.Query().Get("before_id") != "":
		before = true
		if idx := modelIndex(entries, r.URL.Query().Get("before_id")); idx >= 0 {
			end = idx
		} else {
			start, end = 0, 0
		}
	}

	if end > start && end-start > limit {
		if before {
			start = end - limit
		} else {
			end = start + limit
		}
	}
	page := entries[start:end]
	data := make([]any, 0, len(page))
	for _, m := range page {
		data = append(data, anthropicModel(m))
	}
	first, last := "", ""
	if len(page) > 0 {
		first, last = page[0].ID, page[len(page)-1].ID
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": data, "has_more": end < len(entries),
		"first_id": first, "last_id": last,
	})
}

func modelIndex(entries []OpenAIModel, id string) int {
	for i, m := range entries {
		if m.ID == id {
			return i
		}
	}
	return -1
}

func writeAnthropicError(w http.ResponseWriter, status int, typ, message string) {
	writeJSON(w, status, map[string]any{
		"type":  "error",
		"error": map[string]any{"type": typ, "message": message},
	})
}

// inspectRef resolves bundle admission metadata through the scheduler's
// injectable inspector (tests) or the real host inspector.
func (s *Server) inspectRef(refStr string) (BundleInfo, error) {
	if s.Inspect != nil {
		return s.Inspect(refStr)
	}
	if s.Scheduler != nil && s.Scheduler.opts.Inspect != nil {
		return s.Scheduler.opts.Inspect(refStr)
	}
	return inspectBundle(refStr)
}

// serveGateway validates and proxies one JSON inference request.
func (s *Server) serveGateway(w http.ResponseWriter, r *http.Request, capability, upstreamPath string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, gatewayMaxBody+1))
	if err != nil {
		writeGatewayError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "cannot read request body", "", "", 0)
		return
	}
	if len(body) > gatewayMaxBody {
		writeGatewayError(w, http.StatusRequestEntityTooLarge, "request_too_large", "invalid_request_error", "request body is too large", "", "", 0)
		return
	}
	var parsed struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		// OpenAI returns code/param null for a body it cannot parse; an invented
		// code would make a gateway branch on something the provider never sends.
		writeGatewayError(w, http.StatusBadRequest, nil, "invalid_request_error", "request body must be valid JSON", "", "", 0)
		return
	}
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.setModel(parsed.Model)
		tracker.setStream(parsed.Stream)
		tracker.refineCategoryFromBody(body)
	}
	requested, fail := selectGatewayModel(parsed.Model, "")
	if fail != nil {
		s.recordGatewayDiagnostic(r, parsed.Model, capability, fail)
		fail.write(w)
		return
	}
	resolved, fail := s.resolveRequestModel(r.Context(), r, requested)
	if fail != nil {
		s.recordGatewayDiagnostic(r, requested, capability, fail)
		fail.write(w)
		return
	}
	if r.Header.Get("Content-Type") == "" {
		r.Header.Set("Content-Type", "application/json")
	}
	s.serveModelRequest(w, r, capability, upstreamPath, stripGatewayModelQuery(r.URL.RawQuery), resolved, bytes.NewReader(body), int64(len(body)))
}

// serveModelRequest runs the shared preload/resident/lease/proxy pipeline for
// a request whose model has already been selected.
func (s *Server) serveModelRequest(w http.ResponseWriter, r *http.Request, capability, upstreamPath, rawQuery string, resolved ResolvedModel, body io.Reader, contentLength int64) {
	refStr := resolved.Ref
	modelID := resolved.Requested
	if modelID == "" {
		modelID = modelIDForRef(refStr)
	}
	reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
	if reqID == "" {
		reqID = newGatewayRequestID()
	}
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.setModel(modelID)
		tracker.setRequestID(reqID)
	}
	r = r.WithContext(withSchedulerRequestID(r.Context(), reqID))
	if r.Header.Get("X-Request-Id") == "" {
		r.Header.Set("X-Request-Id", reqID)
	}
	_, fail := s.prepareGatewayInfo(r.Context(), refStr, modelID, capability)
	if fail != nil {
		serverLogf("sched admit id=%s model=%s outcome=error status=%d code=%v", reqID, modelID, fail.Status, fail.Code)
		s.recordGatewayDiagnostic(r, modelID, capability, fail)
		fail.write(w)
		return
	}
	if fail := s.fastFailInferenceQueue(w, r, refStr, modelID); fail != nil {
		serverLogf("sched admit id=%s model=%s outcome=error status=%d code=%v", reqID, modelID, fail.Status, fail.Code)
		s.recordGatewayDiagnostic(r, modelID, capability, fail)
		fail.write(w)
		return
	}
	lease, trace, gerr := s.acquireForRequestTrace(r.Context(), refStr, modelID)
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.setAcquireTrace(trace)
	}
	if gerr != nil {
		if tracker := analyticsTrackerFrom(r); tracker != nil {
			tracker.setEndReason("rejected")
		}
		serverLogf("sched admit id=%s model=%s outcome=error status=%d code=%v", reqID, modelID, gerr.Status, gerr.Code)
		s.recordGatewayDiagnostic(r, modelID, capability, gerr)
		gerr.write(w)
		return
	}
	defer lease.Release()

	endpoint, ok := s.Manager.Endpoint(refStr)
	if !ok {
		serverLogf("sched admit id=%s model=%s outcome=error status=503 code=model_starting", reqID, modelID)
		s.recordDiagnostic(DiagnosticEvent{
			Level: "warning", Kind: "resource", Event: "inference_deferred",
			RequestID: reqID, Model: modelID, Message: "model endpoint is not ready",
			Details: map[string]any{"http_status": http.StatusServiceUnavailable, "code": "model_starting", "capability": capability},
		})
		writeGatewayError(w, http.StatusServiceUnavailable, "model_starting", "server_busy",
			"model endpoint is not ready", modelID, "", 2)
		return
	}
	if timeout := s.nonGatedTimeout(refStr, r.Method, r.URL.Path); timeout > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		r = r.WithContext(ctx)
	}
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.markSubmitted()
	}
	s.proxyGateway(w, r, endpoint, r.Method, upstreamPath, rawQuery, refStr, modelID, body, contentLength)
}

// requestIsGated reports whether the route holds an inference slot. Health
// unknown is treated as gated so a timeout never cuts a long inference short.
func (s *Server) requestIsGated(refStr, method, path string) bool {
	if s.Manager == nil {
		return true
	}
	routes, ok := s.Manager.GatedRoutes(refStr)
	if !ok {
		return true
	}
	for _, route := range routes {
		if route.Method == method && route.Path == path {
			return true
		}
	}
	return false
}

// nonGatedTimeout returns a request timeout for routes that do not hold an
// inference slot. Non-gated work is expected to be quick; a hanging handler
// must not keep a gateway connection forever.
func (s *Server) nonGatedTimeout(refStr, method, path string) time.Duration {
	if s.NonGatedTimeoutSeconds <= 0 || s.requestIsGated(refStr, method, path) {
		return 0
	}
	return time.Duration(s.NonGatedTimeoutSeconds) * time.Second
}

// fastFailInferenceQueue rejects a gated request when the serve host's queue is
// already full, without waiting for the child. The child remains authoritative:
// a stale or missing snapshot falls through to the normal proxy path.
func (s *Server) fastFailInferenceQueue(w http.ResponseWriter, r *http.Request, refStr, modelID string) *gatewayFailure {
	if s.Manager == nil {
		return nil
	}
	health, ok := s.Manager.Health(refStr)
	if !ok || health.QueueMax <= 0 || health.QueueDepth < health.QueueMax {
		return nil
	}
	path := r.URL.Path
	for _, route := range health.GatedRoutes {
		if route.Method == r.Method && route.Path == path {
			serverLogf("sched fastfail id=%s model=%s route=%s queue_depth=%d queue_max=%d outcome=reject",
				logID(schedulerRequestID(r.Context())), modelID, r.Method+" "+path, health.QueueDepth, health.QueueMax)
			return &gatewayFailure{
				Status: http.StatusTooManyRequests, Code: "queue_full",
				Type: "rate_limit_error", Message: "the model inference queue is full",
				Ref: modelID, Retry: 5,
			}
		}
	}
	return nil
}

// prepareGateway applies the auto-pull, serve and capability gates shared by
// JSON, multipart, and WebSocket routes.
func (s *Server) prepareGateway(ctx context.Context, refStr, modelID, capability string) *gatewayFailure {
	_, fail := s.prepareGatewayInfo(ctx, refStr, modelID, capability)
	return fail
}

// validateServingInfo applies the run-only/serve-mode/capability admission
// checks shared by the full gateway path and the ready-resident fast path.
func (s *Server) validateServingInfo(info BundleInfo, modelID, capability string) *gatewayFailure {
	if info.RunOnly {
		return &gatewayFailure{Status: http.StatusBadRequest, Code: "model_not_servable", Type: "invalid_request_error",
			Message: "bundle has no serve entry", Ref: modelID}
	}
	if !info.EngineServe {
		return &gatewayFailure{Status: http.StatusBadRequest, Code: "model_not_servable", Type: "invalid_request_error",
			Message: "bundle serve mode is not engine; flashserver only serves python engine bundles", Ref: modelID}
	}
	if capability != "" && !hasCapability(info.Capabilities, capability) {
		return &gatewayFailure{Status: http.StatusBadRequest, Code: "unsupported_capability", Type: "invalid_request_error",
			Message: fmt.Sprintf("model does not declare %s", capability), Ref: modelID}
	}
	access := normalizeAccess(ModelAccess{}, info, info.Capabilities)
	if access.Scope == accessScopeVendorOnly {
		msg := "model is restricted to vendor-only use"
		if access.RestrictionReason != "" {
			msg += ": " + access.RestrictionReason
		}
		return &gatewayFailure{Status: http.StatusForbidden, Code: "model_restricted", Type: "permission_error",
			Message: msg, Ref: modelID}
	}
	if !accessAllowsMethod(access, capability) {
		return &gatewayFailure{Status: http.StatusForbidden, Code: "method_restricted", Type: "permission_error",
			Message: fmt.Sprintf("model does not allow capability %s", capability), Ref: modelID}
	}
	if s.Scheduler == nil {
		return &gatewayFailure{Status: http.StatusServiceUnavailable, Code: "no_placement", Type: "server_error",
			Message: "scheduler is not configured", Ref: modelID}
	}
	return nil
}

// prepareGatewayInfo is prepareGateway plus the manifest admission metadata.
func (s *Server) prepareGatewayInfo(ctx context.Context, refStr, modelID, capability string) (BundleInfo, *gatewayFailure) {
	// Ready-resident fast path: skip disk/preload checks and use the cached
	// admission metadata. A resident can only exist after these checks passed.
	if s.Scheduler != nil && s.Scheduler.ReadyResident(refStr) {
		if info, err := s.inspectRef(refStr); err == nil {
			if fail := s.validateServingInfo(info, modelID, capability); fail != nil {
				return BundleInfo{}, fail
			}
			serverLogf("gateway ready model=%s capability=%s", modelID, capability)
			return info, nil
		}
	}
	if !s.assetsReady(ctx, refStr) && s.preloads().state(refStr) != preloadReady && !s.AutoPull {
		return BundleInfo{}, &gatewayFailure{Status: http.StatusNotFound, Code: "model_not_found", Type: "invalid_request_error",
			Message: "model is not preloaded and auto_pull is disabled", Ref: modelID}
	}
	ready, jobID, err := s.ensurePreload(ctx, modelID, refStr, "", "", modelref.DeviceTag(s.deviceQueryID(ctx)), false, false)
	if err != nil {
		return BundleInfo{}, &gatewayFailure{Status: http.StatusServiceUnavailable, Code: "model_preparing", Type: "server_busy",
			Message: err.Error(), Ref: modelID, Retry: 5}
	}
	if !ready {
		return BundleInfo{}, &gatewayFailure{Status: http.StatusServiceUnavailable, Code: "model_preparing", Type: "server_busy",
			Message: "model is being preloaded", Ref: modelID, JobID: jobID, Retry: s.preloadRetryAfter(jobID)}
	}
	info, err := s.inspectRef(refStr)
	if err != nil {
		return BundleInfo{}, &gatewayFailure{Status: http.StatusNotFound, Code: "model_not_found", Type: "invalid_request_error",
			Message: "model is not available: " + err.Error(), Ref: modelID}
	}
	if fail := s.validateServingInfo(info, modelID, capability); fail != nil {
		return BundleInfo{}, fail
	}
	serverLogf("gateway ready model=%s capability=%s", modelID, capability)
	return info, nil
}

// gatewayFailure is a mapped gateway error.
type gatewayFailure struct {
	Status  int
	Code    string
	Type    string
	Message string
	Ref     string
	JobID   string
	Retry   int
	// UnparsableBody reports a body that is not JSON. OpenAI answers it with a
	// null code and param, so no plugin-facing code is invented for it.
	UnparsableBody bool
}

func (e *gatewayFailure) write(w http.ResponseWriter) {
	var code any = e.Code
	if e.UnparsableBody {
		code = nil
	}
	writeGatewayError(w, e.Status, code, e.Type, e.Message, e.Ref, e.JobID, e.Retry)
}

// acquireForRequest waits for a resident according to resident_start_wait and
// the placement timeout, then maps scheduler failures to OpenAI-style errors.
func (s *Server) acquireForRequest(ctx context.Context, refStr, modelID string) (*Lease, *gatewayFailure) {
	lease, _, fail := s.acquireForRequestTrace(ctx, refStr, modelID)
	return lease, fail
}

// acquireForRequestTrace is acquireForRequest plus the scheduler phase trace.
func (s *Server) acquireForRequestTrace(ctx context.Context, refStr, modelID string) (*Lease, AcquireTrace, *gatewayFailure) {
	if modelID == "" {
		modelID = modelIDForRef(refStr)
	}
	startWait := s.ResidentStartWaitSeconds
	if startWait <= 0 {
		startWait = 10
	}
	queueWait := s.QueueTimeoutSeconds
	if queueWait < 0 {
		queueWait = 0
	}
	wait := time.Duration(startWait+queueWait+1) * time.Second
	// Waiting past the model's own start budget cannot succeed: the scheduler
	// gives up on the start at that point.
	if budget := s.startTimeout(); budget > 0 && wait > budget {
		wait = budget
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()

	lease, trace, err := s.Scheduler.AcquireContext(waitCtx, refStr)
	if err == nil {
		return lease, trace, nil
	}
	if ctx.Err() != nil {
		return nil, trace, &gatewayFailure{Status: 499, Code: "client_closed", Type: "invalid_request_error", Message: "client closed the request"}
	}
	var pe *PlacementError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "queue_full":
			return nil, trace, &gatewayFailure{Status: http.StatusTooManyRequests, Code: "queue_full", Type: "server_busy",
				Message: "the model queue is full", Ref: modelID, Retry: 5}
		default:
			retry := 0
			if pe.Reason == reasonResourceExhausted {
				retry = 5
			}
			msg := "no placement is currently available"
			if pe.Reason != "" {
				msg += ": " + pe.Reason
			}
			return nil, trace, &gatewayFailure{Status: http.StatusServiceUnavailable, Code: "no_placement", Type: "server_error",
				Message: msg, Ref: modelID, Retry: retry}
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		if s.Scheduler.Resident(refStr) {
			// Tell the caller when the start is expected to finish instead of a
			// fixed short backoff: a 15 GB model legitimately needs a minute.
			retry := s.Scheduler.StartRetrySeconds(refStr)
			if retry <= 0 {
				retry = 2
			}
			return nil, trace, &gatewayFailure{Status: http.StatusServiceUnavailable, Code: "model_starting", Type: "server_busy",
				Message: "model is starting", Ref: modelID, Retry: retry}
		}
		return nil, trace, &gatewayFailure{Status: http.StatusServiceUnavailable, Code: "no_placement", Type: "server_error",
			Message: "model is waiting for resources", Ref: modelID, Retry: 5}
	}
	return nil, trace, &gatewayFailure{Status: http.StatusBadGateway, Code: "model_start_failed", Type: "server_error",
		Message: err.Error(), Ref: modelID}
}

// proxyGateway forwards the request to the child serve endpoint and streams the
// response. The child endpoint is never exposed to the caller. The method,
// upstream path, and query are preserved so bundle-owned custom routes work
// unchanged.
func (s *Server) proxyGateway(w http.ResponseWriter, r *http.Request, endpoint, method, upstreamPath, rawQuery, refStr, responseModel string, body io.Reader, contentLength int64) {
	target := strings.TrimRight(endpoint, "/") + upstreamPath
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	// r.Context() is canceled when the client disconnects, so the derived
	// context already propagates cancellation. The deprecated CloseNotifier
	// path panics if CloseNotify is called after ServeHTTP returns.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	reqID := schedulerRequestID(r.Context())
	up, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		s.recordDiagnostic(DiagnosticEvent{
			Level: "error", Kind: "inference", Event: "inference_failed",
			RequestID: reqID, Model: responseModel, Message: err.Error(),
			Details: map[string]any{"phase": "request_build", "route": method + " " + upstreamPath},
		})
		writeGatewayError(w, http.StatusInternalServerError, "proxy_error", "server_error", err.Error(), responseModel, "", 0)
		return
	}
	if contentLength >= 0 {
		up.ContentLength = contentLength
	}
	copyGatewayRequestHeaders(up.Header, r.Header)
	client := &http.Client{}
	resp, err := client.Do(up)
	if err != nil {
		if tracker := analyticsTrackerFrom(r); tracker != nil {
			tracker.setOutcome(outcomeNoResponse)
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if tracker := analyticsTrackerFrom(r); tracker != nil {
				tracker.setEndReason("upstream_timeout")
			}
			serverLogf("sched nongated id=%s model=%s route=%s outcome=timeout",
				logID(schedulerRequestID(r.Context())), responseModel, method+" "+upstreamPath)
			s.recordDiagnostic(DiagnosticEvent{
				Level: "error", Kind: "inference", Event: "inference_timeout",
				RequestID: reqID, Model: responseModel, Message: "the non-gated request exceeded its timeout",
				Details: map[string]any{"phase": "upstream_connect", "route": method + " " + upstreamPath},
			})
			writeGatewayError(w, http.StatusGatewayTimeout, "request_timeout", "server_error",
				"the non-gated request exceeded its timeout", responseModel, "", 0)
			return
		}
		if r.Context().Err() != nil {
			if tracker := analyticsTrackerFrom(r); tracker != nil {
				tracker.setEndReason("client_closed")
			}
			s.recordDiagnostic(DiagnosticEvent{
				Level: "info", Kind: "inference", Event: "client_closed",
				RequestID: reqID, Model: responseModel, Message: "client closed the request",
				Details: map[string]any{"phase": "upstream_connect", "route": method + " " + upstreamPath},
			})
			return
		}
		if tracker := analyticsTrackerFrom(r); tracker != nil {
			tracker.setEndReason("no_response")
		}
		s.recordDiagnostic(DiagnosticEvent{
			Level: "error", Kind: "inference", Event: "inference_failed",
			RequestID: reqID, Model: responseModel, Message: err.Error(),
			Details: map[string]any{"phase": "upstream_connect", "route": method + " " + upstreamPath},
		})
		writeGatewayError(w, http.StatusBadGateway, "proxy_error", "server_error", err.Error(), responseModel, "", 0)
		return
	}
	defer resp.Body.Close()
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		if resp.StatusCode >= http.StatusBadRequest {
			tracker.setOutcome(outcomeFailed)
			tracker.setEndReason("upstream_error")
		} else {
			tracker.setOutcome(outcomeSuccess)
			tracker.setEndReason("completed")
		}
	}
	if resp.StatusCode >= http.StatusBadRequest {
		s.recordDiagnostic(DiagnosticEvent{
			Level: "error", Kind: "inference", Event: "inference_failed",
			RequestID: reqID, Model: responseModel, Message: "model endpoint returned an error",
			Details: map[string]any{"phase": "upstream_response", "route": method + " " + upstreamPath, "upstream_status": resp.StatusCode},
		})
	}
	if s.Manager != nil {
		s.Manager.RecordHealthHeaders(refStr, resp.Header)
	}
	copyGatewayHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)

	contentType := resp.Header.Get("Content-Type")
	flusher, _ := w.(http.Flusher)
	hintOOM := false
	if resp.StatusCode >= http.StatusBadRequest {
		hintOOM = s.legacyNoVRAM(refStr)
	}
	switch {
	case strings.Contains(contentType, "text/event-stream"):
		rewriteSSEModel(resp.Body, w, responseModel, flusher, hintOOM)
	case strings.Contains(contentType, "application/json"):
		rewriteJSONModel(resp.Body, w, responseModel, hintOOM, resp.ContentLength)
	default:
		_, _ = io.Copy(w, resp.Body)
	}
}

// copyGatewayRequestHeaders forwards the client request surface to the child
// while stripping hop-by-hop headers, the gateway credentials, cookies, and
// Accept-Encoding (so the Go client negotiates and decompresses the response).
func copyGatewayRequestHeaders(dst, src http.Header) {
	for name, values := range src {
		switch strings.ToLower(name) {
		case "host", "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
			"te", "trailer", "transfer-encoding", "upgrade", "content-length", "accept-encoding",
			"authorization", "x-flashcli-token", "x-flashcli-repo", "x-flashcli-version", "cookie":
			continue
		}
		for _, v := range values {
			dst.Add(name, v)
		}
	}
}

// legacyNoVRAM reports whether ref has no declared VRAM requirement. It is only
// called for error responses, so the extra manifest read is rare.
func (s *Server) legacyNoVRAM(refStr string) bool {
	info, err := s.inspectRef(refStr)
	return err == nil && info.MinVRAMMiB <= 0
}

func (s *Server) preloadRetryAfter(jobID string) int {
	if s.Jobs == nil || jobID == "" {
		return 5
	}
	j, ok := s.Jobs.Get(jobID)
	if !ok {
		return 5
	}
	j.mu.Lock()
	started := j.StartedAt
	state := j.State
	events := append([]Event(nil), j.Events...)
	j.mu.Unlock()
	if state == "failed" {
		return 0
	}
	age := time.Since(started)
	if age < 0 {
		age = 0
	}
	if pct, ok := lastProgressPercent(events); ok && pct > 0 && pct < 100 {
		eta := age.Seconds() * (100 - pct) / pct
		return clampInt(int(math.Ceil(eta)), 5, 60)
	}
	switch {
	case age < time.Minute:
		return 5
	case age < 5*time.Minute:
		return 15
	case age < 15*time.Minute:
		return 30
	default:
		return 60
	}
}

func lastProgressPercent(events []Event) (float64, bool) {
	for i := len(events) - 1; i >= 0; i-- {
		msg := events[i].Message
		idx := strings.LastIndex(msg, "%")
		if idx <= 0 {
			continue
		}
		start := idx - 1
		for start >= 0 && (msg[start] >= '0' && msg[start] <= '9' || msg[start] == '.') {
			start--
		}
		v, err := strconv.ParseFloat(msg[start+1:idx], 64)
		if err == nil {
			return v, true
		}
	}
	return 0, false
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func hasCapability(capabilities []string, want string) bool {
	for _, cap := range capabilities {
		if cap == want {
			return true
		}
	}
	return false
}

// writeGatewayError writes the OpenAI error envelope. code is nil when the
// request body could not be parsed: OpenAI returns code/param null there, and a
// gateway client must not branch on a code the provider never sends. The gateway
// never points at a single field, so param is always null.
func writeGatewayError(w http.ResponseWriter, status int, code any, typ, message, model, jobID string, retry int) {
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
	}
	if jobID != "" {
		w.Header().Set("X-Flashcli-Preload-Job", jobID)
	}
	codeText := "-"
	if code != nil {
		codeText = fmt.Sprint(code)
	}
	serverLogf("gateway error %d %s model=%s %s", status, codeText, model, message)
	errObj := map[string]any{"message": message, "type": typ, "param": nil, "code": code}
	if model != "" {
		errObj["model"] = model
	}
	if jobID != "" {
		errObj["job_id"] = jobID
	}
	writeJSON(w, status, map[string]any{"error": errObj})
}

func copyGatewayHeaders(dst, src http.Header) {
	for name, values := range src {
		lower := strings.ToLower(name)
		switch lower {
		case "connection", "transfer-encoding", "content-length", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "upgrade":
			continue
		}
		// Internal admission headers belong to the host↔child hop. X-Request-Id
		// is host-owned: the gateway already set the request correlation header.
		if strings.HasPrefix(lower, "x-flashcli-") || lower == "x-request-id" {
			continue
		}
		for _, v := range values {
			dst.Add(name, v)
		}
	}
}

// rewriteJSONModel rewrites the top-level `model` field when the payload is
// small enough to buffer. Larger payloads are streamed unchanged so a custom
// route's JSON result is never truncated.
func rewriteJSONModel(src io.Reader, w io.Writer, refStr string, hintOOM bool, contentLength int64) {
	const limit = gatewayMaxBody
	if contentLength > limit {
		_, _ = io.Copy(w, src)
		return
	}
	var buf bytes.Buffer
	n, err := io.CopyN(&buf, src, limit+1)
	if err != nil && !errors.Is(err, io.EOF) {
		_, _ = w.Write(buf.Bytes())
		return
	}
	if n > limit {
		_, _ = w.Write(buf.Bytes())
		_, _ = io.Copy(w, src)
		return
	}
	blob := buf.Bytes()
	if hintOOM && looksLikeOOM(string(blob)) {
		blob = addOOMHint(blob)
	}
	if out, ok := rewriteModelBlob(blob, refStr); ok {
		_, _ = w.Write(out)
		return
	}
	_, _ = w.Write(blob)
}

// addOOMHint appends actionable guidance to an error payload from a legacy
// bundle that does not declare resources.min_vram_mib.
func addOOMHint(blob []byte) []byte {
	const hint = "the bundle does not declare resources.min_vram_mib; set it to its measured peak VRAM so flashserver can place it safely"
	var v map[string]any
	if err := json.Unmarshal(blob, &v); err != nil {
		return blob
	}
	switch errValue := v["error"].(type) {
	case map[string]any:
		if msg, ok := errValue["message"].(string); ok && msg != "" {
			errValue["message"] = msg + " (" + hint + ")"
		} else {
			errValue["hint"] = hint
		}
	case string:
		v["error"] = errValue + " (" + hint + ")"
	default:
		v["hint"] = hint
	}
	out, err := json.Marshal(v)
	if err != nil {
		return blob
	}
	return out
}

func rewriteModelBlob(blob []byte, refStr string) ([]byte, bool) {
	var v map[string]any
	if err := json.Unmarshal(blob, &v); err != nil {
		return nil, false
	}
	// Only rewrite a string model id. Custom routes may use `model` for a
	// structured object; leaving it untouched avoids corrupting their payload.
	if _, ok := v["model"].(string); !ok {
		return nil, false
	}
	v["model"] = refStr
	out, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	return out, true
}

func rewriteSSEModel(src io.Reader, w io.Writer, refStr string, flusher http.Flusher, hintOOM bool) {
	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 64*1024), gatewayMaxBody)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload != "" && payload != "[DONE]" {
				updated := payload
				if hintOOM && looksLikeOOM(payload) {
					updated = string(addOOMHint([]byte(payload)))
				}
				if out, ok := rewriteModelBlob([]byte(updated), refStr); ok {
					line = "data: " + string(out)
				} else if updated != payload {
					line = "data: " + updated
				}
			}
		}
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			return
		}
		if line == "" && flusher != nil {
			flusher.Flush()
		}
	}
}

// serveMultipart buffers a bounded multipart body, extracts `model`, and
// forwards the exact body to the child.
func (s *Server) serveMultipart(w http.ResponseWriter, r *http.Request, capability, upstreamPath string) {
	requested, body, fail := s.readMultipartModel(w, r)
	if fail != nil {
		fail.write(w)
		return
	}
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.setModel(requested)
	}
	requested, fail = selectGatewayModel(requested, "")
	if fail != nil {
		fail.write(w)
		return
	}
	resolved, fail := s.resolveRequestModel(r.Context(), r, requested)
	if fail != nil {
		fail.write(w)
		return
	}
	s.serveModelRequest(w, r, capability, upstreamPath, stripGatewayModelQuery(r.URL.RawQuery), resolved, bytes.NewReader(body), int64(len(body)))
}

// readMultipartModel buffers the multipart body (up to the upload limit) and
// extracts the `model` part without consuming the body the child must receive.
func (s *Server) readMultipartModel(w http.ResponseWriter, r *http.Request) (string, []byte, *gatewayFailure) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		return "", nil, &gatewayFailure{Status: http.StatusBadRequest, Code: "invalid_multipart", Type: "invalid_request_error",
			Message: "expected multipart/form-data with a boundary"}
	}
	limit := s.maxUploadBytes()
	var buf bytes.Buffer
	reader := multipart.NewReader(io.TeeReader(http.MaxBytesReader(w, r.Body, limit), &buf), params["boundary"])
	refStr := ""
	for {
		part, perr := reader.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(perr, &maxErr) {
				return "", nil, &gatewayFailure{Status: http.StatusRequestEntityTooLarge, Code: "request_too_large", Type: "invalid_request_error",
					Message: "multipart body is too large"}
			}
			return "", nil, &gatewayFailure{Status: http.StatusBadRequest, Code: "invalid_multipart", Type: "invalid_request_error",
				Message: "cannot parse multipart body: " + perr.Error()}
		}
		if part.FormName() == "model" {
			value, _ := io.ReadAll(io.LimitReader(part, 512))
			refStr = strings.TrimSpace(string(value))
		} else {
			_, _ = io.Copy(io.Discard, part)
		}
		_ = part.Close()
	}
	return refStr, buf.Bytes(), nil
}

func (s *Server) maxUploadBytes() int64 {
	if s.MaxUploadBytes > 0 {
		return s.MaxUploadBytes
	}
	return defaultGatewayMaxUpload
}

// serveRealtime proxies WS /v1/realtime. The model is a FlashHub namespace/model
// or a bundle ref in the query string; it is validated, preloaded and leased
// before the upgrade.
func (s *Server) serveRealtime(w http.ResponseWriter, r *http.Request) {
	requested := strings.TrimSpace(r.URL.Query().Get("model"))
	if requested == "" {
		writeGatewayError(w, http.StatusBadRequest, "model_required", "invalid_request_error", "model is required", "", "", 0)
		return
	}
	reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
	if reqID == "" {
		reqID = newGatewayRequestID()
	}
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.setModel(requested)
		tracker.setRequestID(reqID)
		tracker.setStream(true)
	}
	r = r.WithContext(withSchedulerRequestID(r.Context(), reqID))
	if r.Header.Get("X-Request-Id") == "" {
		r.Header.Set("X-Request-Id", reqID)
	}
	resolved, fail := s.resolveRequestModel(r.Context(), r, requested)
	if fail != nil {
		fail.write(w)
		return
	}
	refStr := resolved.Ref
	modelID := resolved.Requested
	if modelID == "" {
		modelID = modelIDForRef(refStr)
	}
	_, fail = s.prepareGatewayInfo(r.Context(), refStr, modelID, "openai.realtime")
	if fail != nil {
		s.recordGatewayDiagnostic(r, modelID, "openai.realtime", fail)
		fail.write(w)
		return
	}
	lease, trace, gerr := s.acquireForRequestTrace(r.Context(), refStr, modelID)
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.setAcquireTrace(trace)
	}
	if gerr != nil {
		s.recordGatewayDiagnostic(r, modelID, "openai.realtime", gerr)
		gerr.write(w)
		return
	}
	defer lease.Release()
	endpoint, ok := s.Manager.Endpoint(refStr)
	if !ok {
		s.recordDiagnostic(DiagnosticEvent{
			Level: "warning", Kind: "resource", Event: "inference_deferred",
			RequestID: reqID, Model: modelID, Message: "model endpoint is not ready",
			Details: map[string]any{"http_status": http.StatusServiceUnavailable, "code": "model_starting", "capability": "openai.realtime"},
		})
		writeGatewayError(w, http.StatusServiceUnavailable, "model_starting", "server_busy",
			"model endpoint is not ready", modelID, "", 2)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	wsURL := strings.Replace(strings.TrimRight(endpoint, "/"), "http", "ws", 1) + "/v1/realtime"
	if r.URL.RawQuery != "" {
		wsURL += "?" + r.URL.RawQuery
	}
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.markSubmitted()
	}
	target, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		if tracker := analyticsTrackerFrom(r); tracker != nil {
			tracker.setOutcome(outcomeNoResponse)
		}
		s.recordDiagnostic(DiagnosticEvent{
			Level: "error", Kind: "inference", Event: "inference_failed",
			RequestID: reqID, Model: modelID, Message: "cannot reach the model realtime endpoint",
			Details: map[string]any{"phase": "realtime_connect", "route": "GET /v1/realtime"},
		})
		writeGatewayError(w, http.StatusBadGateway, "proxy_error", "server_error",
			"cannot reach the model realtime endpoint", modelID, "", 0)
		return
	}
	defer target.Close(websocket.StatusNormalClosure, "")
	client, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		if tracker := analyticsTrackerFrom(r); tracker != nil {
			tracker.setOutcome(outcomeNoResponse)
		}
		return
	}
	if tracker := analyticsTrackerFrom(r); tracker != nil {
		tracker.setOutcome(outcomeSuccess)
	}
	defer client.Close(websocket.StatusNormalClosure, "")

	errc := make(chan error, 2)
	go pipeWebSocket(ctx, client, target, errc)
	go pipeWebSocket(ctx, target, client, errc)
	<-errc
	cancel()
}

func pipeWebSocket(ctx context.Context, src, dst *websocket.Conn, errc chan<- error) {
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			errc <- err
			return
		}
		if err := dst.Write(ctx, typ, data); err != nil {
			errc <- err
			return
		}
	}
}
