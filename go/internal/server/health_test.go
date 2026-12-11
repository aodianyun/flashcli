package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/modelrun"
)

type healthServe struct {
	fakeServe
	health   modelrun.ServeHealth
	healthOK bool
}

func (p *healthServe) Health(context.Context) (modelrun.ServeHealth, error) {
	if !p.healthOK {
		return modelrun.ServeHealth{}, context.DeadlineExceeded
	}
	return p.health, nil
}

func newHealthManager(ref string, health modelrun.ServeHealth) *Manager {
	return &Manager{instances: map[string]*instance{
		ref: {
			ref:         ref,
			process:     &healthServe{fakeServe: fakeServe{ref: ref, endpoint: "http://127.0.0.1:1"}, health: health, healthOK: true},
			health:      health,
			healthAt:    time.Now(),
			healthKnown: true,
			routesKnown: true,
		},
	}}
}

func TestFastFailInferenceQueueOnlyForGatedPaths(t *testing.T) {
	ref := "xym/demo:1.0.0"
	health := modelrun.ServeHealth{
		QueueDepth: 1,
		QueueMax:   1,
		GatedRoutes: []modelrun.RouteKey{
			{Method: http.MethodPost, Path: "/v1/chat/completions"},
		},
	}
	s := &Server{Manager: newHealthManager(ref, health)}

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if fail := s.fastFailInferenceQueue(httptest.NewRecorder(), req, ref, "xym/demo"); fail == nil {
		t.Fatal("gated request with a full queue was not rejected")
	} else if fail.Status != http.StatusTooManyRequests || fail.Code != "queue_full" {
		t.Fatalf("failure = %+v", fail)
	}

	custom := httptest.NewRequest(http.MethodPost, "/v1/sessions", nil)
	if fail := s.fastFailInferenceQueue(httptest.NewRecorder(), custom, ref, "xym/demo"); fail != nil {
		t.Fatalf("non-gated path fast-failed: %+v", fail)
	}

	// A stale snapshot must fall through to the child.
	m := newHealthManager(ref, health)
	m.instances[ref].healthAt = time.Now().Add(-10 * time.Second)
	s = &Server{Manager: m}
	if fail := s.fastFailInferenceQueue(httptest.NewRecorder(), req, ref, "xym/demo"); fail != nil {
		t.Fatalf("stale snapshot fast-failed: %+v", fail)
	}
}

func TestRecordHealthHeadersKeepsGatedRoutes(t *testing.T) {
	ref := "xym/demo:1.0.0"
	health := modelrun.ServeHealth{
		QueueMax:    64,
		GatedRoutes: []modelrun.RouteKey{{Method: http.MethodPost, Path: "/v1/chat/completions"}},
	}
	m := newHealthManager(ref, health)
	header := http.Header{}
	header.Set("X-Flashcli-Active-Tasks", "2")
	header.Set("X-Flashcli-Queue-Depth", "3")
	header.Set("X-Flashcli-Queue-Max", "64")
	m.RecordHealthHeaders(ref, header)

	got, ok := m.Health(ref)
	if !ok {
		t.Fatal("health snapshot not recorded")
	}
	if got.ActiveTasks != 2 || got.QueueDepth != 3 || got.QueueMax != 64 {
		t.Fatalf("health = %+v", got)
	}
	if len(got.GatedRoutes) != 1 || got.GatedRoutes[0].Path != "/v1/chat/completions" {
		t.Fatalf("gated routes lost: %+v", got.GatedRoutes)
	}
}

func TestInferenceBusyUsesFreshSnapshot(t *testing.T) {
	ref := "xym/demo:1.0.0"
	m := newHealthManager(ref, modelrun.ServeHealth{ActiveTasks: 1})
	if !m.InferenceBusy(ref) {
		t.Fatal("active task not reported busy")
	}
	m.instances[ref].health = modelrun.ServeHealth{State: "idle", Idle: true}
	m.instances[ref].healthAt = time.Now()
	if m.InferenceBusy(ref) {
		t.Fatal("idle snapshot reported busy")
	}
	m.instances[ref].health = modelrun.ServeHealth{State: "draining", Idle: true}
	m.instances[ref].healthAt = time.Now()
	if !m.InferenceBusy(ref) {
		t.Fatal("draining host reported idle")
	}
}

func TestNonGatedTimeoutClassification(t *testing.T) {
	ref := "xym/demo:1.0.0"
	health := modelrun.ServeHealth{
		GatedRoutes: []modelrun.RouteKey{{Method: http.MethodPost, Path: "/v1/chat/completions"}},
	}
	s := &Server{Manager: newHealthManager(ref, health), NonGatedTimeoutSeconds: 30}
	if got := s.nonGatedTimeout(ref, http.MethodPost, "/v1/chat/completions"); got != 0 {
		t.Fatalf("gated timeout = %v", got)
	}
	if got := s.nonGatedTimeout(ref, http.MethodPost, "/v1/sessions"); got != 30*time.Second {
		t.Fatalf("non-gated timeout = %v", got)
	}
	if got := s.nonGatedTimeout("unknown:1", http.MethodPost, "/v1/sessions"); got != 0 {
		t.Fatalf("unknown health timeout = %v", got)
	}

	// Counts go stale after 2 s, but routes are static for one child process:
	// a non-gated route must still get its timeout and a gated route must not.
	m := newHealthManager(ref, health)
	m.instances[ref].healthAt = time.Now().Add(-10 * time.Second)
	s = &Server{Manager: m, NonGatedTimeoutSeconds: 30}
	if got := s.nonGatedTimeout(ref, http.MethodPost, "/v1/chat/completions"); got != 0 {
		t.Fatalf("stale gated timeout = %v", got)
	}
	if got := s.nonGatedTimeout(ref, http.MethodPost, "/v1/sessions"); got != 30*time.Second {
		t.Fatalf("stale non-gated timeout = %v", got)
	}
}

func TestProxyGatewayNonGatedTimeoutReturns504(t *testing.T) {
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer child.Close()

	s := &Server{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/v1/sessions", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	s.proxyGateway(rec, req, child.URL, http.MethodGet, "/v1/sessions", "", "xym/demo:1.0.0", "xym/demo", nil, 0)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "request_timeout") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestWaitDrainedWaitsForBackgroundWork(t *testing.T) {
	ref := "xym/demo:1.0.0"
	m := newHealthManager(ref, modelrun.ServeHealth{ActiveTasks: 1})
	s := &Server{Manager: m, Scheduler: NewScheduler(nil, SchedulerOptions{})}
	done := make(chan bool, 1)
	go func() { done <- s.waitDrained(context.Background(), ref, time.Second) }()

	select {
	case <-done:
		t.Fatal("waitDrained returned while a background task was running")
	case <-time.After(100 * time.Millisecond):
	}
	m.mu.Lock()
	m.instances[ref].health.ActiveTasks = 0
	m.instances[ref].healthAt = time.Now()
	m.mu.Unlock()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("waitDrained did not observe the background task finishing")
		}
	case <-time.After(time.Second):
		t.Fatal("waitDrained did not finish")
	}
}

func TestManagerDrainAndResumeControl(t *testing.T) {
	ref := "xym/demo:1.0.0"
	var drained atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__flashcli/drain":
			drained.Store(true)
			w.WriteHeader(http.StatusOK)
		case "/__flashcli/resume":
			drained.Store(false)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	proc := &healthServe{fakeServe: fakeServe{ref: ref, endpoint: srv.URL}, healthOK: true}
	m := &Manager{instances: map[string]*instance{
		ref: {ref: ref, process: proc, healthKnown: true, healthAt: time.Now()},
	}}
	if err := m.Drain(context.Background(), ref); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if !drained.Load() {
		t.Fatal("drain endpoint was not called")
	}
	if err := m.Resume(context.Background(), ref); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if drained.Load() {
		t.Fatal("resume endpoint was not called")
	}
}

func TestReaperKeepsBackgroundBusyResident(t *testing.T) {
	ref := "xym/demo:1.0.0"
	m := newHealthManager(ref, modelrun.ServeHealth{ActiveTasks: 1})
	s := NewScheduler(m, SchedulerOptions{IdleStopSeconds: 1, VRAMHeadroomMiB: 512})
	s.residents[ref] = &resident{
		ref: ref, state: residentReady, lastUsed: time.Now().Add(-time.Hour),
	}
	s.reap()
	if _, ok := s.residents[ref]; !ok {
		t.Fatal("background-busy resident was reaped")
	}
}
