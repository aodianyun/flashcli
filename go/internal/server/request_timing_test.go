package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/manifest"
)

func TestRequestPhaseTimingAndDetail(t *testing.T) {
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Fail") != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"message":"boom"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		time.Sleep(12 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(12 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":6,\"total_tokens\":9}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer child.Close()

	refStr := "flashcli-bundle/demo:1.0.0"
	healthy := make(chan struct{})
	launcher := &gatewayLauncher{endpoint: child.URL, blockHealthy: healthy}
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	s := gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, gpuManifest(t)))
	h := s.Handler()

	// Cold start: the first request waits for resident readiness.
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for launcher.callCount() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
		close(healthy)
	}()
	streamBody := `{"model":"` + refStr + `","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	rec, _ := analyticsCall(t, h, http.MethodPost, "/v1/chat/completions", streamBody,
		map[string]string{"X-Request-Id": "req-cold"})
	if rec.Code != http.StatusOK {
		t.Fatalf("cold chat = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Request-Id"); got != "req-cold" {
		t.Fatalf("response request id = %q", got)
	}
	// Warm call after the resident is ready.
	rec, _ = analyticsCall(t, h, http.MethodPost, "/v1/chat/completions", streamBody,
		map[string]string{"X-Request-Id": "req-warm"})
	if rec.Code != http.StatusOK {
		t.Fatalf("warm chat = %d: %s", rec.Code, rec.Body.String())
	}

	// Concurrent calls share the ready resident and both complete with their own id.
	var wg sync.WaitGroup
	for _, id := range []string{"req-conc-1", "req-conc-2"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			rec, _ := analyticsCall(t, h, http.MethodPost, "/v1/chat/completions", streamBody,
				map[string]string{"X-Request-Id": id})
			if rec.Code != http.StatusOK {
				t.Errorf("%s status = %d: %s", id, rec.Code, rec.Body.String())
			}
		}(id)
	}
	wg.Wait()

	// Failure sample: upstream 500 is recorded as failed with an end reason.
	rec, _ = analyticsCall(t, h, http.MethodPost, "/v1/chat/completions",
		`{"model":"`+refStr+`","messages":[{"role":"user","content":"fail"}]}`,
		map[string]string{"X-Request-Id": "req-fail", "X-Test-Fail": "1"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("failure chat = %d: %s", rec.Code, rec.Body.String())
	}

	// Missing request id is generated and echoed in the response header.
	rec, _ = analyticsCall(t, h, http.MethodPost, "/v1/chat/completions", streamBody, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("generated-id chat = %d: %s", rec.Code, rec.Body.String())
	}
	generated := rec.Header().Get("X-Request-Id")
	if !strings.HasPrefix(generated, "gw-") {
		t.Fatalf("generated response request id = %q", generated)
	}

	getRecord := func(id string) map[string]any {
		t.Helper()
		rec, body := analyticsCall(t, h, http.MethodGet, "/api/v1/requests/"+id, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("detail %s = %d: %s", id, rec.Code, rec.Body.String())
		}
		return body
	}

	cold := getRecord("req-cold")
	if cold["cold_start"] != true || cold["load_ms"].(float64) <= 0 || cold["queue_ms"].(float64) < 0 {
		t.Fatalf("cold timing = %v", cold)
	}
	if cold["prefill_ms"].(float64) <= 0 || cold["decode_ms"].(float64) <= 0 || cold["ttft_ms"].(float64) <= 0 {
		t.Fatalf("cold phase timing = %v", cold)
	}
	if cold["device"] == "" || cold["end_reason"] != "completed" || cold["model_switched"] != false {
		t.Fatalf("cold metadata = %v", cold)
	}

	warm := getRecord("req-warm")
	if warm["cold_start"] != false || warm["model_switched"] != false || warm["load_ms"].(float64) != 0 {
		t.Fatalf("warm timing = %v", warm)
	}
	if warm["prefill_ms"].(float64) <= 0 || warm["decode_ms"].(float64) <= 0 {
		t.Fatalf("warm phase timing = %v", warm)
	}
	if warm["end_reason"] != "completed" || warm["output_tokens_per_second"].(float64) <= 0 {
		t.Fatalf("warm completion = %v", warm)
	}

	failed := getRecord("req-fail")
	if failed["outcome"] != outcomeFailed || failed["end_reason"] != "upstream_error" {
		t.Fatalf("failure record = %v", failed)
	}
	if failed["prefill_ms"] != nil || failed["decode_ms"] != nil {
		t.Fatalf("non-stream failure must not invent phase timings: %v", failed)
	}

	for _, id := range []string{"req-conc-1", "req-conc-2"} {
		rec := getRecord(id)
		if rec["outcome"] != outcomeSuccess || rec["cold_start"] != false {
			t.Fatalf("concurrent record %s = %v", id, rec)
		}
	}
	generatedRec := getRecord(generated)
	if generatedRec["request_id"] != generated {
		t.Fatalf("generated record = %v", generatedRec)
	}

	// Filter by request_id on the list and detail 404.
	rec, list := analyticsCall(t, h, http.MethodGet, "/api/v1/requests?request_id=req-warm", "", nil)
	if rec.Code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("request_id filter = %d: %s", rec.Code, rec.Body.String())
	}
	rec, _ = analyticsCall(t, h, http.MethodGet, "/api/v1/requests/no-such-id", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing detail = %d, want 404", rec.Code)
	}
}

// TestAcquireTraceModelSwitch verifies the model_switched flag when an idle
// resident is evicted to admit a different model.
func TestAcquireTraceModelSwitch(t *testing.T) {
	launcher := &lifecycleLauncher{}
	a, b := "a:1", "b:1"
	manifests := map[string]*manifest.Manifest{a: vramManifest(t, 4096), b: vramManifest(t, 4096)}
	inv := &mutableInventory{inv: singleGPUInventory(8 << 30)}
	s := newSchedulerWith(t, launcher, manifests, inv.Get, SchedulerOptions{VRAMHeadroomMiB: 512, MaxLoaded: 1})

	leaseA, traceA, err := s.AcquireContext(context.Background(), a)
	if err != nil {
		t.Fatalf("acquire a: %v", err)
	}
	if !traceA.ColdStart {
		t.Fatalf("cold start trace = %+v", traceA)
	}
	leaseA.Release()

	leaseB, traceB, err := s.AcquireContext(context.Background(), b)
	if err != nil {
		t.Fatalf("acquire b: %v", err)
	}
	defer leaseB.Release()
	if !traceB.ColdStart || !traceB.ModelSwitched {
		t.Fatalf("switch trace = %+v, want cold_start and model_switched", traceB)
	}
}
