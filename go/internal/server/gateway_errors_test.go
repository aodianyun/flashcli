package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGatewayReservedMethodsMatrix(t *testing.T) {
	cases := []struct {
		path    string
		methods []string
		ok      bool
	}{
		{"/v1/chat/completions", []string{http.MethodPost}, true},
		{"/v1/audio/transcriptions/", []string{http.MethodPost}, true},
		{"/v1/videos", []string{http.MethodPost, http.MethodGet, http.MethodHead}, true},
		{"/v1/models", []string{http.MethodGet, http.MethodHead}, true},
		{"/v1/realtime", []string{http.MethodGet, http.MethodHead}, true},
		{"/v1/models/x", []string{http.MethodGet, http.MethodHead}, true},
		{"/v1/videos/id", []string{http.MethodGet, http.MethodHead, http.MethodDelete}, true},
		{"/v1/videos/id/content", []string{http.MethodGet, http.MethodHead}, true},
		{"/v1/videos/id/extra", nil, true},
		{"/v1/audios", []string{http.MethodPost, http.MethodGet, http.MethodHead}, true},
		{"/v1/audios/id", []string{http.MethodGet, http.MethodHead, http.MethodDelete}, true},
		{"/v1/audios/id/content", []string{http.MethodGet, http.MethodHead}, true},
		{"/v1/audios/id/extra", nil, true},
		{"/v1/music", []string{http.MethodPost, http.MethodGet, http.MethodHead}, true},
		{"/v1/music/id", []string{http.MethodGet, http.MethodHead, http.MethodDelete}, true},
		{"/v1/music/id/content", []string{http.MethodGet, http.MethodHead}, true},
		{"/v1/music/", []string{http.MethodPost, http.MethodGet, http.MethodHead}, true},
		{"/v1/audio/spec", nil, false},
		{"/v1/responses/id", []string{http.MethodGet, http.MethodHead, http.MethodDelete}, true},
		{"/v1/responses/id/cancel", []string{http.MethodPost}, true},
		{"/v1/responses/id/extra", nil, true},
		{"/v1/custom", nil, false},
	}
	for _, tc := range cases {
		methods, ok := gatewayReservedMethods(tc.path)
		if ok != tc.ok || strings.Join(methods, ",") != strings.Join(tc.methods, ",") {
			t.Errorf("%s = %v,%v want %v,%v", tc.path, methods, ok, tc.methods, tc.ok)
		}
	}
}

func TestCustomGatewayRequestBranches(t *testing.T) {
	s := &Server{MaxUploadBytes: 1024}

	req := httptest.NewRequest(http.MethodPost, "/v1/custom?model=flashcli-bundle/a:1", &errorReader{})
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	if _, _, _, fail := s.customGatewayRequest(rec, req); fail == nil || fail.Code != "invalid_request_error" {
		t.Fatalf("read error = %+v", fail)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/custom?model=flashcli-bundle/a:1", strings.NewReader("{"))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	if _, _, _, fail := s.customGatewayRequest(rec, req); fail == nil || !fail.UnparsableBody || fail.Code != "" {
		t.Fatalf("invalid JSON = %+v", fail)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/custom", strings.NewReader("x"))
	req.Header.Set("Content-Type", "multipart/form-data")
	rec = httptest.NewRecorder()
	if _, _, _, fail := s.customGatewayRequest(rec, req); fail == nil || fail.Code != "invalid_multipart" {
		t.Fatalf("invalid multipart = %+v", fail)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/custom?model=flashcli-bundle/a:1", strings.NewReader("raw"))
	req.ContentLength = 3
	body, length := gatewayStreamBody(req), gatewayStreamLength(req)
	if body == nil || length != 3 {
		t.Fatalf("stream body = %v len=%d", body, length)
	}
	for _, r := range []*http.Request{
		{Body: nil},
		{Body: http.NoBody, ContentLength: 0},
		{Body: io.NopCloser(strings.NewReader("x")), ContentLength: 0},
	} {
		if gatewayStreamBody(r) != nil || gatewayStreamLength(r) != 0 {
			t.Fatalf("empty stream body = %v,%d", gatewayStreamBody(r), gatewayStreamLength(r))
		}
	}
}

func TestPrepareGatewayErrorBranches(t *testing.T) {
	refStr := "flashcli-bundle/demo:1.0.0"

	s := &Server{AutoPull: false}
	if fail := s.prepareGateway(context.Background(), refStr, refStr, "openai.chat"); fail == nil || fail.Code != "model_not_found" {
		t.Fatalf("auto-pull disabled = %+v", fail)
	}

	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	s = gatewayTestServer(t, source, &gatewayLauncher{endpoint: "http://127.0.0.1:1"}, gatewayInspect(source.caps, gpuManifest(t)))
	s.Puller = nil
	if fail := s.prepareGateway(context.Background(), refStr, refStr, "openai.chat"); fail == nil || fail.Code != "model_preparing" {
		t.Fatalf("preload error = %+v", fail)
	}

	source.ready.Store(true)
	s = gatewayTestServer(t, source, &gatewayLauncher{endpoint: "http://127.0.0.1:1"}, gatewayInspect(source.caps, gpuManifest(t)))
	s.Inspect = func(string) (BundleInfo, error) { return BundleInfo{}, io.ErrUnexpectedEOF }
	if fail := s.prepareGateway(context.Background(), refStr, refStr, "openai.chat"); fail == nil || fail.Code != "model_not_found" {
		t.Fatalf("inspect error = %+v", fail)
	}

	s.Inspect = func(string) (BundleInfo, error) { return BundleInfo{RunOnly: true}, nil }
	if fail := s.prepareGateway(context.Background(), refStr, refStr, "openai.chat"); fail == nil || fail.Code != "model_not_servable" {
		t.Fatalf("run-only = %+v", fail)
	}

	s.Inspect = func(string) (BundleInfo, error) { return BundleInfo{EngineServe: false, Manifest: gpuManifest(t)}, nil }
	if fail := s.prepareGateway(context.Background(), refStr, refStr, "openai.chat"); fail == nil || fail.Code != "model_not_servable" ||
		!strings.Contains(fail.Message, "not engine") {
		t.Fatalf("non-engine = %+v", fail)
	}

	s.Inspect = gatewayInspect(source.caps, gpuManifest(t))
	s.Scheduler = nil
	if fail := s.prepareGateway(context.Background(), refStr, refStr, "openai.chat"); fail == nil || fail.Code != "no_placement" {
		t.Fatalf("nil scheduler = %+v", fail)
	}
}

func TestAcquireForRequestBranches(t *testing.T) {
	refStr := "flashcli-bundle/demo:1.0.0"
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	s := gatewayTestServer(t, source, &gatewayLauncher{endpoint: "http://127.0.0.1:1"}, gatewayInspect(source.caps, gpuManifest(t)))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.ResidentStartWaitSeconds = 0
	s.QueueTimeoutSeconds = -1
	if _, fail := s.acquireForRequest(ctx, refStr, refStr); fail == nil || fail.Status != 499 {
		t.Fatalf("client closed = %+v", fail)
	}

	s.Scheduler = NewScheduler(nil, SchedulerOptions{})
	if _, fail := s.acquireForRequest(context.Background(), refStr, refStr); fail == nil || fail.Code != "model_start_failed" {
		t.Fatalf("scheduler failure = %+v", fail)
	}

	// Resource exhaustion maps to 503 with a retry hint.
	source2 := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source2.ready.Store(true)
	s2 := gatewayTestServer(t, source2, &gatewayLauncher{endpoint: "http://127.0.0.1:1"}, gatewayInspect(source2.caps, gpuManifest(t)))
	s2.Scheduler.opts.MaxLoaded = 1
	lease, err := s2.Scheduler.Acquire(context.Background(), refStr)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	other := "flashcli-bundle/other:1.0.0"
	s2.Scheduler.opts.Inspect = func(string) (BundleInfo, error) {
		return BundleInfo{Name: other, Manifest: gpuManifest(t)}, nil
	}
	if _, fail := s2.acquireForRequest(context.Background(), other, other); fail == nil || fail.Code != "no_placement" || fail.Retry != 5 {
		t.Fatalf("resource exhaustion = %+v", fail)
	}
}

func TestProxyGatewayErrorBranches(t *testing.T) {
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	s := &Server{}
	s.proxyGateway(rec, req, deadURL, "BAD METHOD", "/v1", "", "flashcli-bundle/a:1", "flashcli-bundle/a:1", nil, 0)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("bad method = %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	s.proxyGateway(rec, req, deadURL, http.MethodGet, "/v1", "", "flashcli-bundle/a:1", "flashcli-bundle/a:1", nil, 0)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unreachable = %d: %s", rec.Code, rec.Body.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	s.proxyGateway(rec, req, deadURL, http.MethodGet, "/v1", "", "flashcli-bundle/a:1", "flashcli-bundle/a:1", nil, 0)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("canceled proxy = %d %q", rec.Code, rec.Body.String())
	}
}

func TestProxyGatewaySSEOOMHint(t *testing.T) {
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"CUDA out of memory\"}}\n\n")
	}))
	defer child.Close()
	s := &Server{Inspect: func(string) (BundleInfo, error) { return BundleInfo{}, nil }}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	s.proxyGateway(rec, req, child.URL, http.MethodGet, "/v1", "", "flashcli-bundle/a:1", "flashcli-bundle/a:1", nil, 0)
	if !strings.Contains(rec.Body.String(), "min_vram_mib") {
		t.Fatalf("SSE OOM hint missing: %s", rec.Body.String())
	}
}

func TestGatewayModelDetailAnthropicNotFound(t *testing.T) {
	s := &Server{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/models/missing", nil)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.SetPathValue("id", "missing")
	s.gatewayModel(rec, req)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_found_error") {
		t.Fatalf("anthropic model detail = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestServeRealtimeErrorBranches(t *testing.T) {
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	rec := httptest.NewRecorder()
	s := &Server{}
	s.serveRealtime(rec, httptest.NewRequest(http.MethodGet, "/v1/realtime", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "model_required") {
		t.Fatalf("missing model = %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.serveRealtime(rec, httptest.NewRequest(http.MethodGet, "/v1/realtime?model=short", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_model") {
		t.Fatalf("invalid model = %d: %s", rec.Code, rec.Body.String())
	}

	refStr := "flashcli-bundle/demo:1.0.0"
	rec = httptest.NewRecorder()
	s = &Server{AutoPull: false, Catalog: identityCatalog{}}
	s.serveRealtime(rec, httptest.NewRequest(http.MethodGet, "/v1/realtime?model="+refStr, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("prepare failure = %d: %s", rec.Code, rec.Body.String())
	}

	source := &flipSource{ref: refStr, caps: []string{"openai.realtime"}}
	source.ready.Store(true)
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not a websocket", http.StatusBadRequest)
	}))
	defer child.Close()
	launcher := &gatewayLauncher{endpoint: child.URL}
	s = gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, gpuManifest(t)))
	rec = httptest.NewRecorder()
	s.serveRealtime(rec, httptest.NewRequest(http.MethodGet, "/v1/realtime?model="+refStr, nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("dial failure = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestServeGatewayBodyReadAndContentTypeDefault(t *testing.T) {
	s := &Server{Catalog: identityCatalog{}}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", &errorReader{})
	rec := httptest.NewRecorder()
	s.serveGateway(rec, req, "openai.chat", "/v1/chat/completions")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("read error = %d: %s", rec.Code, rec.Body.String())
	}

	refStr := "flashcli-bundle/demo:1.0.0"
	var gotType string
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotType = r.Header.Get("Content-Type")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"child","choices":[]}`)
	}))
	defer child.Close()
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	s = gatewayTestServer(t, source, &gatewayLauncher{endpoint: child.URL}, gatewayInspect(source.caps, gpuManifest(t)))
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"`+refStr+`","messages":[]}`))
	rec = httptest.NewRecorder()
	s.serveGateway(rec, req, "openai.chat", "/v1/chat/completions")
	if rec.Code != http.StatusOK {
		t.Fatalf("default content type = %d: %s", rec.Code, rec.Body.String())
	}
	if gotType != "application/json" {
		t.Fatalf("upstream content type = %q", gotType)
	}
}

func TestReadMultipartMalformedBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader("not multipart"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	rec := httptest.NewRecorder()
	if _, _, fail := (&Server{}).readMultipartModel(rec, req); fail == nil || fail.Code != "invalid_multipart" {
		t.Fatalf("malformed multipart = %+v", fail)
	}
}

func TestRewriteSSEWriteError(t *testing.T) {
	rewriteSSEModel(strings.NewReader("data: {}\n"), failingWriter{}, "flashcli-bundle/a:1", nil, false)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestServeRealtimeAcquireFailure(t *testing.T) {
	refStr := "flashcli-bundle/demo:1.0.0"
	source := &flipSource{ref: refStr, caps: []string{"openai.realtime"}}
	source.ready.Store(true)
	s := gatewayTestServer(t, source, &gatewayLauncher{endpoint: "http://127.0.0.1:1"}, gatewayInspect(source.caps, gpuManifest(t)))
	s.Inspect = gatewayInspect(source.caps, gpuManifest(t))
	s.Scheduler = NewScheduler(nil, SchedulerOptions{})
	rec := httptest.NewRecorder()
	s.serveRealtime(rec, httptest.NewRequest(http.MethodGet, "/v1/realtime?model="+refStr, nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("acquire failure = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCustomGatewayRequestEmptyJSONQuery(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/v1/custom?model=flashcli-bundle/a:1", bytes.NewReader(nil))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	refStr, body, length, fail := s.customGatewayRequest(rec, req)
	if fail != nil || refStr != "flashcli-bundle/a:1" || length != 0 || body == nil {
		t.Fatalf("empty JSON = %q %v %d %+v", refStr, body, length, fail)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/custom", bytes.NewReader(nil))
	req.Header.Set("Content-Type", "application/json")
	if _, _, _, fail := s.customGatewayRequest(httptest.NewRecorder(), req); fail == nil || fail.Code != "model_required" {
		t.Fatalf("empty JSON without model = %+v", fail)
	}

	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	fw, _ := mw.CreateFormFile("file", "x.bin")
	_, _ = fw.Write([]byte("x"))
	_ = mw.Close()
	req = httptest.NewRequest(http.MethodPost, "/v1/custom", &form)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if _, _, _, fail := s.customGatewayRequest(httptest.NewRecorder(), req); fail == nil || fail.Code != "model_required" {
		t.Fatalf("multipart without model = %+v", fail)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/custom", strings.NewReader("raw"))
	req.Header.Set("Content-Type", "application/octet-stream")
	if _, _, _, fail := s.customGatewayRequest(httptest.NewRecorder(), req); fail == nil || fail.Code != "model_required" {
		t.Fatalf("stream without model = %+v", fail)
	}
}

func TestStripGatewayModelQueryEdges(t *testing.T) {
	cases := map[string]string{
		"":                        "",
		"model=a%2Fb%3A1":         "",
		"a=1&&b=2&":               "a=1&b=2",
		"%6Dodel=a%2Fb%3A1&x=1":   "x=1",
		"x=1&model=a&model=b&y=2": "x=1&y=2",
	}
	for in, want := range cases {
		if got := stripGatewayModelQuery(in); got != want {
			t.Errorf("strip(%q) = %q, want %q", in, got, want)
		}
	}
}
