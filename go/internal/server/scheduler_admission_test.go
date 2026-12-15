package server

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
)

// funcHealthServe lets a test change the child admission snapshot between
// probe iterations without an HTTP server.
type funcHealthServe struct {
	fakeServe
	healthFn func() modelrun.ServeHealth
}

func (p *funcHealthServe) Health(context.Context) (modelrun.ServeHealth, error) {
	return p.healthFn(), nil
}

type drainHarness struct {
	ref       string
	sched     *Scheduler
	proc      *funcHealthServe
	manager   *Manager
	server    *httptest.Server
	drains    atomic.Int32
	resumes   atomic.Int32
	drainCode int
	onDrain   func()
}

func newDrainHarness(t *testing.T, healthFn func() modelrun.ServeHealth) *drainHarness {
	t.Helper()
	h := &drainHarness{ref: "xym/demo:1.0.0", drainCode: http.StatusOK}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__flashcli/drain":
			h.drains.Add(1)
			if h.onDrain != nil {
				h.onDrain()
			}
			w.WriteHeader(h.drainCode)
		case "/__flashcli/resume":
			h.resumes.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.server.Close)
	h.proc = &funcHealthServe{
		fakeServe: fakeServe{ref: h.ref, endpoint: h.server.URL},
		healthFn:  healthFn,
	}
	health := healthFn()
	h.manager = &Manager{instances: map[string]*instance{
		h.ref: {
			ref: h.ref, process: h.proc,
			owners:      map[string]struct{}{ownerScheduler: {}},
			health:      health,
			healthAt:    time.Now(),
			healthKnown: true,
			routesKnown: true,
		},
	}}
	h.sched = NewScheduler(h.manager, SchedulerOptions{IdleStopSeconds: 600})
	h.sched.residents[h.ref] = &resident{ref: h.ref, state: residentReady, lastUsed: time.Now()}
	return h
}

func captureServerLog(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	oldWriter := log.Writer()
	oldFlags := log.Flags()
	log.SetOutput(buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	})
	return buf
}

// syncBuffer is a log sink safe to read while background scheduler work is
// still writing (for example the post-start line that follows call.finish).
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForLog(t *testing.T, buf *syncBuffer, substr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if strings.Contains(buf.String(), substr) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing %q in:\n%s", substr, buf.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func shortDrainIdleWait(t *testing.T) {
	t.Helper()
	old := drainIdleWait
	drainIdleWait = 40 * time.Millisecond
	t.Cleanup(func() { drainIdleWait = old })
}

func TestDrainAndStopStopsAfterChildReportsIdle(t *testing.T) {
	logs := captureServerLog(t)
	h := newDrainHarness(t, func() modelrun.ServeHealth {
		return modelrun.ServeHealth{State: "idle", Idle: true}
	})

	if !h.sched.drainAndStop(h.ref, drainReasonIdle) {
		t.Fatal("drainAndStop did not stop an idle child")
	}
	if h.drains.Load() != 1 || h.resumes.Load() != 0 {
		t.Fatalf("drain/resume calls = %d/%d", h.drains.Load(), h.resumes.Load())
	}
	if h.proc.Running() {
		t.Fatal("child was not stopped")
	}
	if h.sched.Resident(h.ref) {
		t.Fatal("resident was not removed")
	}
	for _, want := range []string{
		"sched drain id=- model=xym/demo:1.0.0 reason=idle",
		"sched stop id=- model=xym/demo:1.0.0 reason=idle outcome=stopping",
		"sched stopped id=- model=xym/demo:1.0.0 outcome=stopped elapsed_ms=",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, logs.String())
		}
	}
}

func TestDrainAndStopResumesWhenCanceledAfterLeaseWait(t *testing.T) {
	logs := captureServerLog(t)
	h := newDrainHarness(t, func() modelrun.ServeHealth {
		return modelrun.ServeHealth{State: "idle", Idle: true}
	})
	old := drainAfterLeaseWait
	drainAfterLeaseWait = func() {
		h.sched.mu.Lock()
		h.sched.drainWaiters[h.ref] = 1
		h.sched.mu.Unlock()
	}
	t.Cleanup(func() { drainAfterLeaseWait = old })

	if h.sched.drainAndStop(h.ref, drainReasonIdle) {
		t.Fatal("drainAndStop stopped after the pre-drain cancellation")
	}
	if h.drains.Load() != 0 {
		t.Fatalf("drain endpoint calls = %d", h.drains.Load())
	}
	if !strings.Contains(logs.String(), "reason=canceled") {
		t.Fatalf("missing canceled resume in:\n%s", logs.String())
	}
}

func TestDrainAndStopResumesWhenChildStaysBusy(t *testing.T) {
	shortDrainIdleWait(t)
	logs := captureServerLog(t)
	h := newDrainHarness(t, func() modelrun.ServeHealth {
		return modelrun.ServeHealth{State: "busy", Idle: false, ActiveTasks: 1}
	})

	if h.sched.drainAndStop(h.ref, drainReasonIdle) {
		t.Fatal("drainAndStop stopped a busy child")
	}
	if h.drains.Load() != 1 || h.resumes.Load() != 1 {
		t.Fatalf("drain/resume calls = %d/%d", h.drains.Load(), h.resumes.Load())
	}
	if !h.proc.Running() {
		t.Fatal("busy child was stopped")
	}
	if got := h.sched.States()[h.ref].State; got != residentReady {
		t.Fatalf("resident state = %s", got)
	}
	if !strings.Contains(logs.String(), "reason=not_idle") {
		t.Fatalf("missing not_idle resume in:\n%s", logs.String())
	}
}

func TestDrainAndStopStopsWhenDrainEndpointFails(t *testing.T) {
	h := newDrainHarness(t, func() modelrun.ServeHealth {
		return modelrun.ServeHealth{State: "idle", Idle: true}
	})
	h.drainCode = http.StatusInternalServerError

	if !h.sched.drainAndStop(h.ref, drainReasonIdle) {
		t.Fatal("drainAndStop did not fall back to the lease-guarded stop")
	}
	if h.drains.Load() != 1 || h.resumes.Load() != 0 {
		t.Fatalf("drain/resume calls = %d/%d", h.drains.Load(), h.resumes.Load())
	}
	if h.proc.Running() {
		t.Fatal("child was not stopped")
	}
}

func TestDrainAndStopResumesWhenDrainIsCanceled(t *testing.T) {
	shortDrainIdleWait(t)
	logs := captureServerLog(t)
	h := newDrainHarness(t, func() modelrun.ServeHealth {
		return modelrun.ServeHealth{State: "busy", Idle: false, ActiveTasks: 1}
	})
	h.onDrain = func() {
		h.sched.mu.Lock()
		h.sched.drainWaiters[h.ref] = 1
		h.sched.mu.Unlock()
	}

	if h.sched.drainAndStop(h.ref, drainReasonIdle) {
		t.Fatal("drainAndStop stopped after the drain was canceled")
	}
	if h.resumes.Load() != 1 {
		t.Fatalf("resume calls = %d", h.resumes.Load())
	}
	if !strings.Contains(logs.String(), "reason=canceled") {
		t.Fatalf("missing canceled resume in:\n%s", logs.String())
	}
}

func TestDrainAndStopResumesWhenLeaseAppearsBeforeStop(t *testing.T) {
	logs := captureServerLog(t)
	h := newDrainHarness(t, func() modelrun.ServeHealth {
		return modelrun.ServeHealth{State: "idle", Idle: true}
	})
	h.onDrain = func() {
		h.sched.mu.Lock()
		h.sched.residents[h.ref].leases = 1
		h.sched.mu.Unlock()
	}

	if h.sched.drainAndStop(h.ref, drainReasonIdle) {
		t.Fatal("drainAndStop stopped while a lease appeared")
	}
	if h.resumes.Load() != 1 {
		t.Fatalf("resume calls = %d", h.resumes.Load())
	}
	h.sched.mu.Lock()
	r := h.sched.residents[h.ref]
	h.sched.mu.Unlock()
	if r == nil || r.leases != 1 || r.state != residentBusy {
		t.Fatalf("resident after aborted stop = %+v", r)
	}
	if !strings.Contains(logs.String(), "reason=stop_aborted") {
		t.Fatalf("missing stop_aborted resume in:\n%s", logs.String())
	}
}

func TestDrainAndStopReturnsFalseWithoutResident(t *testing.T) {
	h := newDrainHarness(t, func() modelrun.ServeHealth { return modelrun.ServeHealth{} })
	if h.sched.drainAndStop("missing:1", drainReasonIdle) {
		t.Fatal("drainAndStop stopped a missing resident")
	}
	if h.drains.Load() != 0 {
		t.Fatal("drain endpoint was called for a missing resident")
	}
}

func TestBeginStopGuards(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{})
	if _, ok := s.beginStop("missing:1", drainReasonIdle); ok {
		t.Fatal("beginStop accepted a missing resident")
	}
	s.residents["starting:1"] = &resident{state: residentStarting}
	if _, ok := s.beginStop("starting:1", drainReasonIdle); ok {
		t.Fatal("beginStop accepted a starting resident")
	}
	call := &startCall{done: make(chan struct{})}
	s.residents["stopping:1"] = &resident{state: residentStopping}
	s.stopping["stopping:1"] = call
	if got, ok := s.beginStop("stopping:1", drainReasonIdle); !ok || got != call {
		t.Fatalf("beginStop existing stop = %v/%v", got, ok)
	}
	s.residents["draining:1"] = &resident{state: residentDraining}
	s.stopping["draining:1"] = call
	if got, ok := s.beginStop("draining:1", drainReasonIdle); !ok || got != call {
		t.Fatalf("beginStop existing drain = %v/%v", got, ok)
	}
}

func stateScheduler(t *testing.T) *Scheduler {
	t.Helper()
	launcher := &recordingLauncher{}
	ref := "a:1"
	manifests := map[string]*manifest.Manifest{ref: gpuManifest(t)}
	return newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{})
}

func TestAcquireReturnsStartingCallError(t *testing.T) {
	s := stateScheduler(t)
	ref := "a:1"
	want := errors.New("start failed")
	call := &startCall{done: make(chan struct{}), err: want}
	close(call.done)
	s.residents[ref] = &resident{ref: ref, state: residentStarting}
	s.starting[ref] = call

	if _, err := s.Acquire(context.Background(), ref); !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
}

func TestAcquireRetriesWhenDrainingHasNoStopCall(t *testing.T) {
	s := stateScheduler(t)
	ref := "a:1"
	s.residents[ref] = &resident{ref: ref, state: residentDraining}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	if _, err := s.Acquire(ctx, ref); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	s.mu.Lock()
	waiters := s.drainWaiters[ref]
	s.mu.Unlock()
	if waiters != 0 {
		t.Fatalf("drain waiters = %d", waiters)
	}
}

func TestAcquireReplansAfterDrainingCallCompletes(t *testing.T) {
	s := stateScheduler(t)
	ref := "a:1"
	call := &startCall{done: make(chan struct{})}
	s.stopping[ref] = call
	s.residents[ref] = &resident{ref: ref, state: residentDraining}
	go func() {
		time.Sleep(20 * time.Millisecond)
		s.stopResident(ref)
	}()

	lease, err := s.Acquire(context.Background(), ref)
	if err != nil {
		t.Fatalf("acquire after drain: %v", err)
	}
	lease.Release()
}

func TestAcquireCancelsWhileStopping(t *testing.T) {
	s := stateScheduler(t)
	ref := "a:1"
	s.residents[ref] = &resident{ref: ref, state: residentStopping}
	s.stopping[ref] = &startCall{done: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if _, err := s.Acquire(ctx, ref); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
}

func TestAcquireCancelsWhileStarting(t *testing.T) {
	s := stateScheduler(t)
	ref := "a:1"
	s.residents[ref] = &resident{ref: ref, state: residentStarting}
	s.starting[ref] = &startCall{done: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if _, err := s.Acquire(ctx, ref); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
}

func TestAcquireSkipsBackgroundBusyEvictionThenTimesOut(t *testing.T) {
	logs := captureServerLog(t)
	launcher := &recordingLauncher{}
	a, b := "a:1", "b:1"
	manifests := map[string]*manifest.Manifest{a: gpuManifest(t), b: gpuManifest(t)}
	s := newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{
		MaxLoaded: 1, QueueTimeoutSeconds: 1,
	})
	s.manager.mu.Lock()
	s.manager.instances[a] = &instance{
		ref: a,
		process: &healthServe{
			fakeServe: fakeServe{ref: a, endpoint: "http://127.0.0.1:1"},
			health:    modelrun.ServeHealth{ActiveTasks: 1},
			healthOK:  true,
		},
		health:      modelrun.ServeHealth{ActiveTasks: 1},
		healthAt:    time.Now(),
		healthKnown: true,
		routesKnown: true,
	}
	s.manager.mu.Unlock()
	s.residents[a] = &resident{ref: a, state: residentReady, lastUsed: time.Now()}

	_, err := s.Acquire(context.Background(), b)
	var pe *PlacementError
	if !errors.As(err, &pe) || pe.Code != "no_placement" {
		t.Fatalf("error = %v", err)
	}
	if count := strings.Count(logs.String(), "outcome=skip reason=background_busy"); count != 1 {
		t.Fatalf("background-busy eviction logged %d times:\n%s", count, logs.String())
	}
}

func TestSchedulerLogsAcquireWithRequestID(t *testing.T) {
	logs := captureServerLog(t)
	s := stateScheduler(t)
	ref := "a:1"
	ctx := withSchedulerRequestID(context.Background(), "req-1")

	lease, err := s.Acquire(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	waitForLog(t, logs, "sched acquire id=req-1 model=a:1 outcome=lease", time.Second)
	waitForLog(t, logs, "sched start id=req-1 model=a:1 outcome=ready", time.Second)
}

func TestSchedulerLogsPlacementWaitOnce(t *testing.T) {
	logs := captureServerLog(t)
	launcher := &recordingLauncher{}
	a, b := "a:1", "b:1"
	manifests := map[string]*manifest.Manifest{a: gpuManifest(t), b: gpuManifest(t)}
	s := newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{
		MaxLoaded: 1, QueueTimeoutSeconds: 2,
	})
	leaseA, err := s.Acquire(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	ctxB := withSchedulerRequestID(context.Background(), "wait-1")
	done := make(chan error, 1)
	go func() {
		lease, err := s.Acquire(ctxB, b)
		if lease != nil {
			lease.Release()
		}
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		waiters := s.waiters
		s.mu.Unlock()
		if waiters == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("request never entered the placement queue")
		}
		time.Sleep(10 * time.Millisecond)
	}
	leaseA.Release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued request did not complete")
	}
	for _, want := range []string{
		"sched wait begin id=wait-1 model=b:1",
		"sched queue id=wait-1 model=b:1",
		"sched wait end id=wait-1 model=b:1",
		"sched acquire id=wait-1 model=b:1 outcome=lease",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, logs.String())
		}
	}
	if count := strings.Count(logs.String(), "sched queue id=wait-1"); count != 1 {
		t.Fatalf("queue line logged %d times:\n%s", count, logs.String())
	}
}

func TestSchedulerLogsPreemption(t *testing.T) {
	logs := captureServerLog(t)
	launcher := &recordingLauncher{}
	a, b := "a:1", "b:1"
	manifests := map[string]*manifest.Manifest{a: gpuManifest(t), b: gpuManifest(t)}
	s := newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{
		MaxLoaded: 1, QueueTimeoutSeconds: 5,
		StarvationSeconds: 1, SwitchCooldownSeconds: 1, MinResidencySeconds: 1,
	})
	leaseA, err := s.Acquire(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	if r := s.residents[a]; r != nil {
		r.readyAt = time.Now().Add(-time.Hour)
		r.startedAt = r.readyAt
	}
	s.mu.Unlock()
	ctxB := withSchedulerRequestID(context.Background(), "preempt-1")
	done := make(chan error, 1)
	go func() {
		lease, err := s.Acquire(ctxB, b)
		if lease != nil {
			lease.Release()
		}
		done <- err
	}()
	waitForLog(t, logs, "sched preempt id=preempt-1 model=b:1 victim=a:1", 5*time.Second)
	leaseA.Release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("preempted acquire did not complete")
	}
}

func TestDrainAndStopResumesWhenDrainIsCanceledAfterIdleProbe(t *testing.T) {
	logs := captureServerLog(t)
	var probes atomic.Int32
	var h *drainHarness
	h = newDrainHarness(t, func() modelrun.ServeHealth {
		if probes.Add(1) > 1 {
			h.sched.mu.Lock()
			h.sched.drainWaiters[h.ref] = 1
			h.sched.mu.Unlock()
		}
		return modelrun.ServeHealth{State: "idle", Idle: true}
	})

	if h.sched.drainAndStop(h.ref, drainReasonIdle) {
		t.Fatal("drainAndStop stopped after the drain was canceled")
	}
	if h.resumes.Load() != 1 {
		t.Fatalf("resume calls = %d", h.resumes.Load())
	}
	if !strings.Contains(logs.String(), "reason=canceled") {
		t.Fatalf("missing canceled resume in:\n%s", logs.String())
	}
}

func TestStopResidentStartingTimeoutRemovesResident(t *testing.T) {
	old := stopResidentWait
	stopResidentWait = 30 * time.Millisecond
	t.Cleanup(func() { stopResidentWait = old })

	s := NewScheduler(nil, SchedulerOptions{})
	ref := "starting:1"
	call := &startCall{done: make(chan struct{})}
	s.residents[ref] = &resident{ref: ref, state: residentStarting}
	s.starting[ref] = call
	s.stopResident(ref)

	s.mu.Lock()
	_, resident := s.residents[ref]
	_, stopping := s.stopping[ref]
	s.mu.Unlock()
	if resident || stopping {
		t.Fatalf("resident=%v stopping=%v after timeout", resident, stopping)
	}
}

func TestAcquireCancelsWhileDraining(t *testing.T) {
	s := stateScheduler(t)
	ref := "a:1"
	s.residents[ref] = &resident{ref: ref, state: residentDraining}
	s.stopping[ref] = &startCall{done: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if _, err := s.Acquire(ctx, ref); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	s.mu.Lock()
	waiters := s.drainWaiters[ref]
	s.mu.Unlock()
	if waiters != 0 {
		t.Fatalf("drain waiters = %d", waiters)
	}
}

func TestSchedulerLogsNilManagerAcquire(t *testing.T) {
	logs := captureServerLog(t)
	s := NewScheduler(nil, SchedulerOptions{})
	ctx := withSchedulerRequestID(context.Background(), "nil-1")
	if _, err := s.Acquire(ctx, "a:1"); err == nil {
		t.Fatal("Acquire with nil manager succeeded")
	}
	waitForLog(t, logs, "sched acquire id=nil-1 model=a:1 outcome=error", time.Second)
}

func TestSchedulerSetterGuards(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{})
	s.SetIdleStopSeconds(-1)
	if got := s.IdleStopSeconds(); got != 0 {
		t.Fatalf("idle stop = %d", got)
	}
	s.SetStartTimeout(0)
	s.mu.Lock()
	startTimeout := s.opts.StartTimeout
	s.mu.Unlock()
	if startTimeout <= 0 {
		t.Fatalf("start timeout = %s", startTimeout)
	}
	s.SetMaxLoaded(-1)
	if got := s.MaxLoaded(); got != 0 {
		t.Fatalf("max loaded = %d", got)
	}
}

func TestStartRetrySeconds(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{StartTimeout: time.Hour})
	if got := s.StartRetrySeconds("missing:1"); got != 0 {
		t.Fatalf("missing retry = %d", got)
	}
	s.residents["paused:1"] = &resident{ref: "paused:1", state: residentStarting}
	if got := s.StartRetrySeconds("paused:1"); got != 0 {
		t.Fatalf("no-deadline retry = %d", got)
	}
	s.residents["starting:1"] = &resident{
		ref: "starting:1", state: residentStarting,
		startDeadline: time.Now().Add(30 * time.Second),
		startedAt:     time.Now().Add(-10 * time.Second),
	}
	if got := s.StartRetrySeconds("starting:1"); got < 20 || got > 31 {
		t.Fatalf("start retry = %d", got)
	}
	s.residents["past:1"] = &resident{
		ref: "past:1", state: residentStarting,
		startDeadline: time.Now().Add(-time.Second),
	}
	if got := s.StartRetrySeconds("past:1"); got != 1 {
		t.Fatalf("past retry = %d", got)
	}
	s.residents["long:1"] = &resident{
		ref: "long:1", state: residentStarting,
		startDeadline: time.Now().Add(2 * time.Hour),
		startedAt:     time.Now(),
	}
	if got := s.StartRetrySeconds("long:1"); got != 300 {
		t.Fatalf("clamped retry = %d", got)
	}

	// With a previous start, the hint follows the expected ready time.
	s.lastStart["known:1"] = 50 * time.Second
	s.residents["known:1"] = &resident{
		ref: "known:1", state: residentStarting,
		startDeadline: time.Now().Add(2 * time.Hour),
		startedAt:     time.Now().Add(-20 * time.Second),
	}
	if got := s.StartRetrySeconds("known:1"); got < 29 || got > 31 {
		t.Fatalf("expected-ready retry = %d", got)
	}
	// A start already slower than its previous one gets a short retry.
	s.lastStart["overdue:1"] = 10 * time.Second
	s.residents["overdue:1"] = &resident{
		ref: "overdue:1", state: residentStarting,
		startDeadline: time.Now().Add(2 * time.Hour),
		startedAt:     time.Now().Add(-40 * time.Second),
	}
	if got := s.StartRetrySeconds("overdue:1"); got != 2 {
		t.Fatalf("overdue retry = %d", got)
	}
	// The expected time never exceeds the remaining budget.
	s.lastStart["budget:1"] = 10 * time.Minute
	s.residents["budget:1"] = &resident{
		ref: "budget:1", state: residentStarting,
		startDeadline: time.Now().Add(20 * time.Second),
		startedAt:     time.Now(),
	}
	if got := s.StartRetrySeconds("budget:1"); got < 19 || got > 20 {
		t.Fatalf("budget-bounded retry = %d", got)
	}
}

func TestStartResidentRecordsLastStart(t *testing.T) {
	launcher := &recordingLauncher{}
	refStr := "xym/demo:1.0.0"
	s := newTestScheduler(t, launcher,
		map[string]*manifest.Manifest{refStr: gpuManifest(t)},
		twoGPUInventory(28<<30),
		SchedulerOptions{})
	defer s.Stop(context.Background(), refStr)
	lease, err := s.Acquire(context.Background(), refStr)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	lease.Release()
	s.mu.Lock()
	_, ok := s.lastStart[refStr]
	s.mu.Unlock()
	if !ok {
		t.Fatal("successful start did not record its duration")
	}
}

func TestWaitLeasesZeroCancelableTimeout(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{})
	s.residents["a:1"] = &resident{ref: "a:1", state: residentBusy, leases: 1}
	if s.waitLeasesZeroCancelable("a:1", drainReasonIdle, 30*time.Millisecond) {
		t.Fatal("waitLeasesZeroCancelable did not time out")
	}
}

func TestMaybePreemptBusyCooldown(t *testing.T) {
	logs := captureServerLog(t)
	ref := "a:1"
	s := NewScheduler(nil, SchedulerOptions{
		StarvationSeconds: 1, SwitchCooldownSeconds: 60, MinResidencySeconds: 1,
	})
	s.residents[ref] = &resident{ref: ref, state: residentBusy, lastUsed: time.Now().Add(-time.Hour)}
	s.mu.Lock()
	s.waitSince[ref] = time.Now().Add(-2 * time.Second)
	s.waitIDs[ref] = "preempt-cool"
	s.lastSwitch = time.Now()
	s.mu.Unlock()
	s.maybePreemptBusy(ref)
	s.mu.Lock()
	_, present := s.residents[ref]
	s.mu.Unlock()
	if !present {
		t.Fatal("victim was preempted during the cooldown")
	}
	if !strings.Contains(logs.String(), "reason=cooldown") {
		t.Fatalf("missing cooldown log:\n%s", logs.String())
	}
}

func TestAcquireDeadlineExpiresBeforeQueueWait(t *testing.T) {
	launcher := &recordingLauncher{}
	a, b := "a:1", "b:1"
	manifests := map[string]*manifest.Manifest{a: gpuManifest(t), b: gpuManifest(t)}
	s := newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{
		MaxLoaded: 1, QueueTimeoutSeconds: 1,
	})
	leaseA, err := s.Acquire(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	defer leaseA.Release()
	orig := s.opts.Inspect
	s.opts.Inspect = func(ref string) (BundleInfo, error) {
		time.Sleep(1100 * time.Millisecond)
		return orig(ref)
	}
	_, err = s.Acquire(context.Background(), b)
	var pe *PlacementError
	if !errors.As(err, &pe) || pe.Code != "no_placement" {
		t.Fatalf("error = %v", err)
	}
}

func TestMaybePreemptBusyNoVictim(t *testing.T) {
	logs := captureServerLog(t)
	s := NewScheduler(nil, SchedulerOptions{
		StarvationSeconds: 1, SwitchCooldownSeconds: 60, MinResidencySeconds: 1,
	})
	s.residents["starting:1"] = &resident{ref: "starting:1", state: residentStarting}
	s.mu.Lock()
	s.waitSince["waiter:1"] = time.Now().Add(-2 * time.Second)
	s.waitIDs["waiter:1"] = "preempt-none"
	s.mu.Unlock()
	s.maybePreemptBusy("waiter:1")
	if !strings.Contains(logs.String(), "reason=no_victim") {
		t.Fatalf("missing no_victim log:\n%s", logs.String())
	}
}

func TestSchedulerInjectsInferenceQueueMax(t *testing.T) {
	launcher := &recordingLauncher{}
	ref := "a:1"
	manifests := map[string]*manifest.Manifest{ref: gpuManifest(t)}
	s := newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{
		InferenceQueueMax: 3,
	})
	lease, err := s.Acquire(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
	env := strings.Join(launcher.env(ref), " ")
	if !strings.Contains(env, "FLASHCLI_SERVE_QUEUE_MAX=3") {
		t.Fatalf("child env missing queue max: %s", env)
	}
}

func TestSchedulerInjectsUnlimitedQueueWhenZero(t *testing.T) {
	launcher := &recordingLauncher{}
	ref := "a:1"
	manifests := map[string]*manifest.Manifest{ref: gpuManifest(t)}
	s := newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{
		InferenceQueueMax: 0,
	})
	lease, err := s.Acquire(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
	env := strings.Join(launcher.env(ref), " ")
	if !strings.Contains(env, "FLASHCLI_SERVE_QUEUE_MAX=0") {
		t.Fatalf("child env missing unlimited queue: %s", env)
	}
}

func TestSchedulerLogHelpers(t *testing.T) {
	ctx := context.Background()
	if got := withSchedulerRequestID(ctx, "  "); got != ctx {
		t.Fatal("blank request id created a new context")
	}
	if got := schedulerRequestID(nil); got != "" {
		t.Fatalf("nil context id = %q", got)
	}
	if got := logID(" "); got != "-" {
		t.Fatalf("blank log id = %q", got)
	}
	if got := logValue(" "); got != "-" {
		t.Fatalf("blank log value = %q", got)
	}
}

func TestAdmissionHelpersWithNilManager(t *testing.T) {
	s := &Server{}
	if !s.requestIsGated("missing:1", http.MethodPost, "/v1/chat/completions") {
		t.Fatal("unknown health must be treated as gated")
	}
	if fail := s.fastFailInferenceQueue(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), "missing:1", "missing"); fail != nil {
		t.Fatalf("fast-fail without a manager = %+v", fail)
	}
	if got := s.nonGatedTimeout("missing:1", http.MethodPost, "/v1/sessions"); got != 0 {
		t.Fatalf("non-gated timeout = %s", got)
	}
}

func TestAcquireForRequestBudgetAndRetry(t *testing.T) {
	launcher := &recordingLauncher{}
	ref := "a:1"
	manifests := map[string]*manifest.Manifest{ref: gpuManifest(t)}
	sched := newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{})
	sched.residents[ref] = &resident{ref: ref, state: residentStarting}
	srv := &Server{
		Scheduler:                   sched,
		ResidentStartTimeoutSeconds: 1,
		ResidentStartWaitSeconds:    10,
		QueueTimeoutSeconds:         0,
	}
	start := time.Now()
	_, fail := srv.acquireForRequest(context.Background(), ref, "")
	if fail == nil || fail.Code != "model_starting" || fail.Retry != 2 {
		t.Fatalf("failure = %+v", fail)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("start wait = %s", elapsed)
	}
}

func TestAcquireForRequestDeadlineWithoutResident(t *testing.T) {
	launcher := &recordingLauncher{}
	ref := "a:1"
	manifests := map[string]*manifest.Manifest{ref: gpuManifest(t)}
	sched := newTestScheduler(t, launcher, manifests, twoGPUInventory(28<<30), SchedulerOptions{})
	sched.residents[ref] = &resident{ref: ref, state: residentStarting}
	sched.starting[ref] = &startCall{done: make(chan struct{})}
	go func() {
		time.Sleep(50 * time.Millisecond)
		sched.mu.Lock()
		delete(sched.residents, ref)
		sched.mu.Unlock()
	}()
	srv := &Server{
		Scheduler:                   sched,
		ResidentStartTimeoutSeconds: 1,
		ResidentStartWaitSeconds:    10,
		QueueTimeoutSeconds:         0,
	}
	_, fail := srv.acquireForRequest(context.Background(), ref, "")
	if fail == nil || fail.Code != "no_placement" || fail.Retry != 5 {
		t.Fatalf("failure = %+v", fail)
	}
}

func TestCancelOverdueStartsLogs(t *testing.T) {
	logs := captureServerLog(t)
	s := NewScheduler(nil, SchedulerOptions{})
	ref := "a:1"
	call := &startCall{done: make(chan struct{}), requestID: "timeout-1"}
	s.residents[ref] = &resident{
		ref: ref, state: residentStarting,
		startedAt:     time.Now().Add(-2 * time.Minute),
		startDeadline: time.Now().Add(-time.Minute),
	}
	s.starting[ref] = call
	s.cancelOverdueStarts()
	s.mu.Lock()
	_, resident := s.residents[ref]
	s.mu.Unlock()
	if resident {
		t.Fatal("overdue resident was not removed")
	}
	select {
	case <-call.done:
	default:
		t.Fatal("overdue start call was not finished")
	}
	if !errors.Is(call.err, errStartTimeout) {
		t.Fatalf("start error = %v", call.err)
	}
	waitForLog(t, logs, "sched start id=timeout-1 model=a:1 outcome=error code=deadline_exceeded", time.Second)
}

func TestFastFailLogsRequestID(t *testing.T) {
	logs := captureServerLog(t)
	ref := "xym/demo:1.0.0"
	health := modelrun.ServeHealth{
		QueueDepth: 1, QueueMax: 1,
		GatedRoutes: []modelrun.RouteKey{{Method: http.MethodPost, Path: "/v1/chat/completions"}},
	}
	s := &Server{Manager: newHealthManager(ref, health)}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req = req.WithContext(withSchedulerRequestID(req.Context(), "fast-1"))
	if fail := s.fastFailInferenceQueue(httptest.NewRecorder(), req, ref, "xym/demo"); fail == nil {
		t.Fatal("gated full queue was not rejected")
	}
	if !strings.Contains(logs.String(), "sched fastfail id=fast-1 model=xym/demo") {
		t.Fatalf("missing fast-fail log:\n%s", logs.String())
	}
}

func TestNonGatedTimeoutLogsRequestID(t *testing.T) {
	logs := captureServerLog(t)
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer child.Close()
	s := &Server{}
	ctx, cancel := context.WithTimeout(withSchedulerRequestID(context.Background(), "ng-1"), 30*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/v1/sessions", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	s.proxyGateway(rec, req, child.URL, http.MethodGet, "/v1/sessions", "", "xym/demo:1.0.0", "xym/demo", nil, 0)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), "sched nongated id=ng-1 model=xym/demo") {
		t.Fatalf("missing non-gated timeout log:\n%s", logs.String())
	}
}
