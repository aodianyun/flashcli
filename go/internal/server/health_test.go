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

func TestProbeHealthFailureModes(t *testing.T) {
	ctx := context.Background()
	m := &Manager{instances: map[string]*instance{}}
	if _, ok := m.ProbeHealth(ctx, "missing:1"); ok {
		t.Fatal("ProbeHealth accepted a missing instance")
	}

	plain := &fakeServe{ref: "plain:1", endpoint: "http://127.0.0.1:1"}
	m.instances["plain:1"] = &instance{ref: "plain:1", process: plain}
	if _, ok := m.ProbeHealth(ctx, "plain:1"); ok {
		t.Fatal("ProbeHealth accepted a process without HealthReporter")
	}

	stopped := &healthServe{
		fakeServe: fakeServe{ref: "stopped:1", endpoint: "http://127.0.0.1:1", stopped: true},
		health:    modelrun.ServeHealth{Idle: true},
		healthOK:  true,
	}
	m.instances["stopped:1"] = &instance{ref: "stopped:1", process: stopped}
	if _, ok := m.ProbeHealth(ctx, "stopped:1"); ok {
		t.Fatal("ProbeHealth accepted a stopped process")
	}

	failing := &healthServe{
		fakeServe: fakeServe{ref: "failing:1", endpoint: "http://127.0.0.1:1"},
		healthOK:  false,
	}
	m.instances["failing:1"] = &instance{ref: "failing:1", process: failing}
	if _, ok := m.ProbeHealth(ctx, "failing:1"); ok {
		t.Fatal("ProbeHealth accepted a failing child")
	}

	healthy := &healthServe{
		fakeServe: fakeServe{ref: "ok:1", endpoint: "http://127.0.0.1:1"},
		health:    modelrun.ServeHealth{State: "idle", Idle: true, ActiveTasks: 0},
		healthOK:  true,
	}
	m.instances["ok:1"] = &instance{ref: "ok:1", process: healthy}
	got, ok := m.ProbeHealth(ctx, "ok:1")
	if !ok || !got.Idle || got.State != "idle" {
		t.Fatalf("ProbeHealth = %+v/%v", got, ok)
	}
}

func TestRecordHealthHeadersParsesAndIgnores(t *testing.T) {
	ref := "xym/demo:1.0.0"
	m := newHealthManager(ref, modelrun.ServeHealth{
		QueueMax:    16,
		GatedRoutes: []modelrun.RouteKey{{Method: http.MethodPost, Path: "/v1/chat/completions"}},
	})
	header := http.Header{}
	header.Set("X-Flashcli-Active-Tasks", "2")
	header.Set("X-Flashcli-Queue-Depth", "3")
	header.Set("X-Flashcli-Queue-Max", "8")
	header.Set("X-Flashcli-In-Flight", "4")
	header.Set("X-Flashcli-State", "busy")
	header.Set("X-Flashcli-Idle", "0")
	m.RecordHealthHeaders(ref, header)
	got, ok := m.Health(ref)
	if !ok {
		t.Fatal("health snapshot not recorded")
	}
	if got.ActiveTasks != 2 || got.QueueDepth != 3 || got.QueueMax != 16 || got.InFlight != 4 ||
		got.State != "busy" || got.Idle || !got.InferenceBusy {
		t.Fatalf("health = %+v", got)
	}
	if len(got.GatedRoutes) != 1 {
		t.Fatalf("gated routes lost: %+v", got.GatedRoutes)
	}

	before := got
	m.RecordHealthHeaders(ref, http.Header{})
	after, _ := m.Health(ref)
	if after.ActiveTasks != before.ActiveTasks || after.QueueDepth != before.QueueDepth {
		t.Fatalf("missing headers changed health: %+v -> %+v", before, after)
	}
	bad := http.Header{}
	bad.Set("X-Flashcli-Active-Tasks", "not-a-number")
	bad.Set("X-Flashcli-Queue-Depth", "3")
	m.RecordHealthHeaders(ref, bad)
	after, _ = m.Health(ref)
	if after.ActiveTasks != before.ActiveTasks {
		t.Fatalf("invalid header changed health: %+v", after)
	}
}

func TestInferenceBusyStates(t *testing.T) {
	ref := "xym/demo:1.0.0"
	m := newHealthManager(ref, modelrun.ServeHealth{State: "busy"})
	if !m.InferenceBusy(ref) {
		t.Fatal("busy state not reported")
	}
	m.instances[ref].health = modelrun.ServeHealth{State: "idle"}
	m.instances[ref].healthAt = time.Now()
	if m.InferenceBusy(ref) {
		t.Fatal("idle state reported busy")
	}
	m.instances[ref].health = modelrun.ServeHealth{ActiveTasks: 1}
	m.instances[ref].healthAt = time.Now()
	if !m.InferenceBusy(ref) {
		t.Fatal("active task not reported busy")
	}
	m.instances[ref].health = modelrun.ServeHealth{QueueDepth: 1}
	m.instances[ref].healthAt = time.Now()
	if !m.InferenceBusy(ref) {
		t.Fatal("queued task not reported busy")
	}
	m.instances[ref].health = modelrun.ServeHealth{InFlight: 1}
	m.instances[ref].healthAt = time.Now()
	if !m.InferenceBusy(ref) {
		t.Fatal("in-flight request not reported busy")
	}
	m.instances[ref].health = modelrun.ServeHealth{}
	m.instances[ref].healthAt = time.Now()
	if m.InferenceBusy(ref) {
		t.Fatal("empty counters reported busy")
	}
}

func TestInferenceBusyStaleSnapshotProbes(t *testing.T) {
	ref := "xym/demo:1.0.0"
	m := newHealthManager(ref, modelrun.ServeHealth{ActiveTasks: 1})
	m.instances[ref].healthAt = time.Now().Add(-10 * time.Second)
	if !m.InferenceBusy(ref) {
		t.Fatal("stale busy snapshot was not probed")
	}
	m.instances[ref].process.(*healthServe).healthOK = false
	m.instances[ref].healthAt = time.Now().Add(-10 * time.Second)
	if m.InferenceBusy(ref) {
		t.Fatal("unreachable child reported busy")
	}
}

func TestServeControlFailureModes(t *testing.T) {
	ctx := context.Background()
	m := &Manager{instances: map[string]*instance{}}
	if err := m.Drain(ctx, "missing:1"); err == nil {
		t.Fatal("Drain accepted a missing instance")
	}
	m.instances["plain:1"] = &instance{ref: "plain:1", process: &fakeServe{ref: "plain:1", endpoint: "http://127.0.0.1:1"}}
	if err := m.Drain(ctx, "plain:1"); err == nil {
		t.Fatal("Drain accepted a process without drain control")
	}
	m.instances["stopped:1"] = &instance{
		ref: "stopped:1",
		process: &healthServe{
			fakeServe: fakeServe{ref: "stopped:1", endpoint: "http://127.0.0.1:1", stopped: true},
			healthOK:  true,
		},
	}
	if err := m.Drain(ctx, "stopped:1"); err == nil {
		t.Fatal("Drain accepted a stopped process")
	}
	m.instances["unreachable:1"] = &instance{
		ref: "unreachable:1",
		process: &healthServe{
			fakeServe: fakeServe{ref: "unreachable:1", endpoint: "http://127.0.0.1:1"},
			healthOK:  true,
		},
	}
	if err := m.Drain(ctx, "unreachable:1"); err == nil {
		t.Fatal("Drain accepted an unreachable child")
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
