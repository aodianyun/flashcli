package server

import (
	"context"
	"encoding/json"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const queryTestRef = "flashcli-bundle/demo:1.0.0"

// Standard routes must preserve non-selector query parameters. Only the
// gateway's model selector is stripped before the child request.
func TestGatewayStandardJSONPreservesNonModelQuery(t *testing.T) {
	child, recorded := newCustomGatewayChild(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"child","choices":[]}`)
	})
	s := customGatewayServer(t, child.URL, []string{"openai.chat"})

	req := httptest.NewRequest(http.MethodPost,
		"/v1/chat/completions?trace=1&model="+url.QueryEscape(queryTestRef),
		strings.NewReader(`{"model":"`+queryTestRef+`","messages":[]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat = %d: %s", rec.Code, rec.Body.String())
	}
	_, path, rawQuery, _, _, _, _ := recorded.snapshot()
	if path != "/v1/chat/completions" || rawQuery != "trace=1" {
		t.Fatalf("forwarded %s?%s", path, rawQuery)
	}
}

func TestGatewayStandardMultipartPreservesNonModelQuery(t *testing.T) {
	child, recorded := newCustomGatewayChild(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"child","text":"ok"}`)
	})
	s := customGatewayServer(t, child.URL, []string{"openai.audio.transcriptions"})
	body, contentType := multipartBody(t, queryTestRef, "audio")

	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions?lang=zh", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("transcription = %d: %s", rec.Code, rec.Body.String())
	}
	_, path, rawQuery, _, _, _, _ := recorded.snapshot()
	if path != "/v1/audio/transcriptions" || rawQuery != "lang=zh" {
		t.Fatalf("forwarded %s?%s", path, rawQuery)
	}
}

// A bundle with no runtime cell for this host must fail immediately with
// no_placement/no_compatible_runtime instead of queueing or retrying.
func TestGatewayNoCompatibleRuntimeMapsTo503(t *testing.T) {
	launcher := &gatewayLauncher{endpoint: "http://127.0.0.1:1"}
	source := &flipSource{ref: queryTestRef, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	unsupported := placementManifest(t, []string{"sm86-cu124-linux-x86_64-py312"}, nil)
	s := gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, unsupported))

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"`+queryTestRef+`","messages":[]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no-compatible status = %d: %s", rec.Code, rec.Body.String())
	}
	var reply map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	errObj, _ := reply["error"].(map[string]any)
	if errObj["code"] != "no_placement" || !strings.Contains(errObj["message"].(string), reasonNoCompatibleRuntime) {
		t.Fatalf("error = %v", reply)
	}
	if got := rec.Header().Get("Retry-After"); got != "" {
		t.Fatalf("permanent error must not set Retry-After, got %q", got)
	}
	if launcher.callCount() != 0 {
		t.Fatalf("launcher calls = %d", launcher.callCount())
	}
}

// A full placement queue must map to 429 queue_full instead of waiting forever.
func TestGatewayPlacementQueueFullMapsTo429(t *testing.T) {
	const a = "flashcli-bundle/a:1.0.0"
	const b = "flashcli-bundle/b:1.0.0"
	source := matrixSource{models: []modelview.Model{
		{Ref: a, CacheKey: "a/1", BundleCached: true, WeightsCached: true, Serve: true, Capabilities: []string{"openai.chat"}},
		{Ref: b, CacheKey: "b/1", BundleCached: true, WeightsCached: true, Serve: true, Capabilities: []string{"openai.chat"}},
	}}
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"child","choices":[]}`)
	}))
	defer child.Close()
	launcher := &gatewayLauncher{endpoint: child.URL}
	s := gatewayTestServer(t, source, launcher, gatewayInspect([]string{"openai.chat"}, gpuManifest(t)))
	s.Scheduler.opts.MaxLoaded = 1
	s.Scheduler.opts.QueueMax = 1
	s.Scheduler.opts.QueueTimeoutSeconds = 5
	s.QueueTimeoutSeconds = 5

	leaseA, err := s.Scheduler.Acquire(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	defer leaseA.Release()

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"`+b+`","messages":[]}`))
		req.Header.Set("Content-Type", "application/json")
		s.Handler().ServeHTTP(rec, req)
		first <- rec
	}()

	deadline := time.Now().Add(3 * time.Second)
	for s.Scheduler.Snapshot().Waiters != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("request did not enter the queue: %+v", s.Scheduler.Snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"`+b+`","messages":[]}`))
	req.Header.Set("Content-Type", "application/json")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("queue full = %d: %s", rec.Code, rec.Body.String())
	}
	var reply map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if code := reply["error"].(map[string]any)["code"]; code != "queue_full" {
		t.Fatalf("error = %v", reply)
	}

	leaseA.Release()
	select {
	case got := <-first:
		if got.Code != http.StatusOK {
			t.Fatalf("queued request = %d: %s", got.Code, got.Body.String())
		}
	case <-time.After(8 * time.Second):
		t.Fatal("queued request did not finish")
	}
}
