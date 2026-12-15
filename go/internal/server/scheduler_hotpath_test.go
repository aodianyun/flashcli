package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

type hotpathCountingSource struct {
	*flipSource
	modelsCalls atomic.Int64
}

func (s *hotpathCountingSource) Models(ctx context.Context) ([]modelview.Model, error) {
	s.modelsCalls.Add(1)
	return s.flipSource.Models(ctx)
}

func TestSchedulerReadyAcquireSkipsInspectAndInventory(t *testing.T) {
	launcher := &recordingLauncher{}
	ref := "xym/demo:1.0.0"
	m := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 1024})
	var inspectCalls, inventoryCalls atomic.Int64
	inspect := func(string) (BundleInfo, error) {
		inspectCalls.Add(1)
		return BundleInfo{Name: "demo", EngineServe: true, Manifest: m, Capabilities: []string{"openai.chat"}}, nil
	}
	inv := twoGPUInventory(28 << 30)
	manager := NewManagerWithOptions(launcher, ManagerOptions{Inspect: inspect})
	s := NewScheduler(manager, SchedulerOptions{
		Inspect:   inspect,
		Inventory: func(context.Context) DeviceInventory { inventoryCalls.Add(1); return inv },
	})
	defer func() { _ = s.Stop(context.Background(), ref) }()

	lease, err := s.Acquire(context.Background(), ref)
	if err != nil {
		t.Fatalf("warm acquire: %v", err)
	}
	lease.Release()
	inspectCalls.Store(0)
	inventoryCalls.Store(0)

	for i := 0; i < 10; i++ {
		lease, err := s.Acquire(context.Background(), ref)
		if err != nil {
			t.Fatalf("ready acquire %d: %v", i, err)
		}
		lease.Release()
	}
	if got := inspectCalls.Load(); got != 0 {
		t.Fatalf("ready acquire called inspect %d times, want 0", got)
	}
	if got := inventoryCalls.Load(); got != 0 {
		t.Fatalf("ready acquire called inventory %d times, want 0", got)
	}
}

func TestGatewayReadyFastPathSkipsPreloadAndInventory(t *testing.T) {
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"child-model","choices":[]}`)
	}))
	defer child.Close()

	ref := "flashcli-bundle/demo:1.0.0"
	caps := []string{"openai.chat"}
	m := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 1024})
	var inspectCalls, inventoryCalls atomic.Int64
	inspect := func(string) (BundleInfo, error) {
		inspectCalls.Add(1)
		return BundleInfo{Name: "demo", EngineServe: true, Manifest: m, Capabilities: caps}, nil
	}
	source := &hotpathCountingSource{flipSource: &flipSource{ref: ref, caps: caps}}
	source.ready.Store(true)
	launcher := &gatewayLauncher{endpoint: child.URL}
	manager := NewManagerWithOptions(launcher, ManagerOptions{Inspect: inspect})
	scheduler := NewScheduler(manager, SchedulerOptions{
		Inspect:   inspect,
		Inventory: func(context.Context) DeviceInventory { inventoryCalls.Add(1); return twoGPUInventory(28 << 30) },
	})
	srv := &Server{
		Source:                   source,
		Catalog:                  identityCatalog{},
		Manager:                  manager,
		Scheduler:                scheduler,
		Jobs:                     NewJobManager(),
		Puller:                   fakePuller{},
		Preload:                  newPreloadStore(t.TempDir() + "/preload.json"),
		Started:                  time.Now(),
		ResidentStartWaitSeconds: 5,
		QueueTimeoutSeconds:      0,
		AutoPull:                 true,
	}
	defer func() { _ = srv.Scheduler.Stop(context.Background(), ref) }()
	handler := srv.Handler()
	body := `{"model":"` + ref + `","messages":[{"role":"user","content":"hi"}]}`
	doRequest := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := doRequest(); rec.Code != http.StatusOK {
		t.Fatalf("warmup = %d: %s", rec.Code, rec.Body.String())
	}
	inspectCalls.Store(0)
	inventoryCalls.Store(0)
	source.modelsCalls.Store(0)

	if rec := doRequest(); rec.Code != http.StatusOK {
		t.Fatalf("ready = %d: %s", rec.Code, rec.Body.String())
	}
	if got := inventoryCalls.Load(); got != 0 {
		t.Fatalf("ready gateway called inventory %d times, want 0", got)
	}
	if got := source.modelsCalls.Load(); got != 0 {
		t.Fatalf("ready gateway called Source.Models %d times, want 0", got)
	}
	if got := inspectCalls.Load(); got > 1 {
		t.Fatalf("ready gateway called inspect %d times, want at most 1", got)
	}
}

func TestInspectBundleCachedRevalidatesFileAndEnvironment(t *testing.T) {
	dir := t.TempDir()
	data := `{
  "format": "flashcli-model-bundle",
  "format_version": 3,
  "protocol_version": 1,
  "name": "vram-test",
  "python_abi": "310",
  "entry": {"run": {"module": "run", "attr": "RunEngine"}},
  "python_dependencies": {"pip": []},
  "runtime": {"sm89-cu124-linux-x86_64-py310": "runtime/test"},
  "resources": {"min_vram_mib": 8192}
}`
	manifestPath := filepath.Join(dir, "flashcli-bundle.json")
	if err := os.WriteFile(manifestPath, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	var probeCalls atomic.Int64
	var sigMu sync.Mutex
	signature := "sm89-cu124"
	setSig := func(v string) { sigMu.Lock(); signature = v; sigMu.Unlock() }
	s := &Server{}
	s.gpuStaticTTL = 10 * time.Millisecond
	s.gpuStaticProbe = func() *preflight.GpuInfo {
		probeCalls.Add(1)
		sigMu.Lock()
		sig := signature
		sigMu.Unlock()
		return &preflight.GpuInfo{Vendor: "nvidia", Accel: sig, RuntimeTag: "124", CudaTag: "124"}
	}

	info1, err := s.inspectBundleCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	info2, err := s.inspectBundleCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info1.Manifest != info2.Manifest {
		t.Fatal("second inspect did not reuse cached manifest")
	}
	if got := probeCalls.Load(); got != 1 {
		t.Fatalf("static gpu probe calls = %d, want 1 within TTL", got)
	}

	// Replace the local manifest with a different size/content/mtime.
	data2 := strings.Replace(data, `"min_vram_mib": 8192`, `"min_vram_mib": 4096 `, 1)
	if err := os.WriteFile(manifestPath, []byte(data2), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(manifestPath, future, future); err != nil {
		t.Fatal(err)
	}
	info3, err := s.inspectBundleCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info3.MinVRAMMiB != 4096 || info3.Manifest == info1.Manifest {
		t.Fatalf("manifest cache did not revalidate after file change: min=%d same=%v", info3.MinVRAMMiB, info3.Manifest == info1.Manifest)
	}

	// Static GPU environment change after TTL must invalidate the derived entry.
	setSig("sm90-cu128")
	time.Sleep(15 * time.Millisecond)
	info4, err := s.inspectBundleCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info4.Manifest == info3.Manifest {
		t.Fatal("manifest cache did not invalidate after static GPU environment change")
	}
	if probeCalls.Load() < 2 {
		t.Fatalf("static gpu probe calls = %d, want refresh after TTL", probeCalls.Load())
	}

	s.invalidateBundleInfoCache(dir)
	info5, err := s.inspectBundleCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info5.Manifest == info4.Manifest {
		t.Fatal("explicit invalidation did not drop cached manifest")
	}
}

func TestGPUStaticInfoCachesAndRefreshes(t *testing.T) {
	var calls atomic.Int64
	s := &Server{}
	s.gpuStaticTTL = 10 * time.Millisecond
	s.gpuStaticProbe = func() *preflight.GpuInfo {
		n := calls.Add(1)
		return &preflight.GpuInfo{Vendor: "nvidia", Accel: "sm", GPUName: string(rune('0' + n))}
	}
	a := s.gpuStaticInfo()
	b := s.gpuStaticInfo()
	if a != b || calls.Load() != 1 {
		t.Fatalf("static info not cached: same=%v calls=%d", a == b, calls.Load())
	}
	time.Sleep(15 * time.Millisecond)
	c := s.gpuStaticInfo()
	if c == a || calls.Load() != 2 {
		t.Fatalf("static info did not refresh: same=%v calls=%d", c == a, calls.Load())
	}
}

func TestManagerDrainWaitUsesBlockingSnapshot(t *testing.T) {
	ref := "xym/demo:1.0.0"
	var query, calls atomic.Value
	var count atomic.Int64
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/__flashcli/drain" {
			http.NotFound(w, r)
			return
		}
		count.Add(1)
		query.Store(r.URL.RawQuery)
		calls.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"drained": true, "status": "ok", "state": "draining", "idle": true,
			"active_tasks": 0, "queue_depth": 0, "in_flight_requests": 0,
			"queue_max": 16, "inference_busy": false, "gated_routes": []any{},
		})
	}))
	defer child.Close()
	proc := &healthServe{fakeServe: fakeServe{ref: ref, endpoint: child.URL}, healthOK: true}
	m := &Manager{instances: map[string]*instance{ref: {ref: ref, process: proc, healthKnown: true, healthAt: time.Now()}}}
	health, supported, err := m.DrainWait(context.Background(), ref, time.Second)
	if err != nil || !supported || !health.Idle {
		t.Fatalf("DrainWait = %+v supported=%v err=%v", health, supported, err)
	}
	if count.Load() != 1 {
		t.Fatalf("drain calls = %d, want 1", count.Load())
	}
	if q, _ := query.Load().(string); !strings.Contains(q, "wait=1") || !strings.Contains(q, "timeout_ms=1000") {
		t.Fatalf("drain query = %q", q)
	}
	cached, ok := m.Health(ref)
	if !ok || !cached.Idle {
		t.Fatalf("cached health = %+v ok=%v", cached, ok)
	}
}

func TestManagerDrainWaitFallsBackForOldHost(t *testing.T) {
	ref := "xym/demo:1.0.0"
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer child.Close()
	proc := &healthServe{fakeServe: fakeServe{ref: ref, endpoint: child.URL}, healthOK: true}
	m := &Manager{instances: map[string]*instance{ref: {ref: ref, process: proc, healthKnown: true, healthAt: time.Now()}}}
	_, supported, err := m.DrainWait(context.Background(), ref, time.Second)
	if err != nil || supported {
		t.Fatalf("old host DrainWait should be unsupported/nil error, got supported=%v err=%v", supported, err)
	}
}

func TestDrainAndStopUsesBlockingChildDrainWithoutHealthPolling(t *testing.T) {
	ref := "xym/demo:1.0.0"
	var drains, resumes, healthCalls atomic.Int64
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__flashcli/drain":
			drains.Add(1)
			if r.URL.Query().Get("wait") == "1" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"drained": true, "status": "ok", "state": "draining", "idle": true,
					"active_tasks": 0, "queue_depth": 0, "in_flight_requests": 0,
					"queue_max": 16, "inference_busy": false, "gated_routes": []any{},
				})
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/__flashcli/resume":
			resumes.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer child.Close()
	proc := &funcHealthServe{
		fakeServe: fakeServe{ref: ref, endpoint: child.URL},
		healthFn: func() modelrun.ServeHealth {
			healthCalls.Add(1)
			return modelrun.ServeHealth{Idle: true, State: "idle"}
		},
	}
	m := &Manager{instances: map[string]*instance{ref: {
		ref: ref, process: proc, owners: map[string]struct{}{ownerScheduler: {}},
		healthKnown: true, healthAt: time.Now(),
	}}}
	s := NewScheduler(m, SchedulerOptions{})
	s.residents[ref] = &resident{ref: ref, state: residentReady, lastUsed: time.Now()}
	if !s.drainAndStop(ref, drainReasonIdle) {
		t.Fatal("drainAndStop did not stop an idle resident")
	}
	if drains.Load() != 1 || resumes.Load() != 0 || healthCalls.Load() != 0 {
		t.Fatalf("drains/resumes/health = %d/%d/%d, want 1/0/0", drains.Load(), resumes.Load(), healthCalls.Load())
	}
}

func TestWaitLeasesZeroWakesOnReleaseEvent(t *testing.T) {
	ref := "xym/demo:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{})
	res := &resident{ref: ref, state: residentBusy, leases: 1}
	s.residents[ref] = res
	done := make(chan bool, 1)
	go func() { done <- s.waitLeasesZeroCancelable(ref, drainReasonIdle, time.Second) }()
	time.Sleep(10 * time.Millisecond)
	s.release(ref, res)
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("lease waiter did not observe release")
		}
	case <-time.After(150 * time.Millisecond):
		t.Fatal("lease waiter was not event-woken")
	}
}

func TestReadyResidentNilScheduler(t *testing.T) {
	var s *Scheduler
	if s.ReadyResident("xym/demo:1.0.0") {
		t.Fatal("nil scheduler reported ready resident")
	}
}

func TestAcquireReusesResidentBecameReadyDuringInspect(t *testing.T) {
	ref := "xym/demo:1.0.0"
	m := vramManifest(t, 1024)
	launcher := &recordingLauncher{}
	manager := NewManagerWithOptions(launcher, ManagerOptions{})
	manager.instances[ref] = &instance{ref: ref, process: &fakeServe{ref: ref, endpoint: "http://127.0.0.1:1"}}
	var s *Scheduler
	insert := false
	inspect := func(string) (BundleInfo, error) {
		if insert {
			insert = false
			s.mu.Lock()
			s.residents[ref] = &resident{ref: ref, state: residentReady, lastUsed: time.Now()}
			s.mu.Unlock()
		}
		return BundleInfo{Name: "demo", EngineServe: true, Manifest: m}, nil
	}
	s = NewScheduler(manager, SchedulerOptions{
		Inspect:   inspect,
		Inventory: func(context.Context) DeviceInventory { return twoGPUInventory(28 << 30) },
	})
	insert = true
	lease, err := s.Acquire(context.Background(), ref)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if got := s.ActiveRequests(ref); got != 1 {
		t.Fatalf("leases = %d, want 1", got)
	}
	lease.Release()
}

func evictRetryFixture(t *testing.T, freeBytes int64) (*Scheduler, *mutableInventory, string, string) {
	t.Helper()
	a, b := "xym/a:1.0.0", "xym/b:1.0.0"
	manifests := map[string]*manifest.Manifest{
		a: vramManifest(t, 4096),
		b: vramManifest(t, 12288),
	}
	inv := &mutableInventory{inv: inventoryFrom([]gpu.Device{{
		Index: 0, Name: "RTX", MemoryTotal: 24 << 30, MemoryFree: freeBytes, ComputeCap: "8.9",
	}}, "")}
	launcher := &recordingLauncher{}
	inspect := func(ref string) (BundleInfo, error) {
		return BundleInfo{Name: ref, EngineServe: true, Manifest: manifests[ref]}, nil
	}
	manager := NewManagerWithOptions(launcher, ManagerOptions{Inspect: inspect})
	s := NewScheduler(manager, SchedulerOptions{
		Inspect:   inspect,
		Inventory: inv.Get,
	})
	leaseA, err := s.Acquire(context.Background(), a)
	if err != nil {
		t.Fatalf("acquire a: %v", err)
	}
	leaseA.Release()
	return s, inv, a, b
}

func TestEvictionRetryAdmitsWhenInventoryFreshnessCatchesUp(t *testing.T) {
	s, inv, a, b := evictRetryFixture(t, 10<<30)
	defer func() {
		_ = s.Stop(context.Background(), a)
		_ = s.Stop(context.Background(), b)
	}()
	go func() {
		time.Sleep(25 * time.Millisecond)
		inv.SetFree(13 << 30)
	}()
	started := time.Now()
	leaseB, err := s.Acquire(context.Background(), b)
	if err != nil {
		t.Fatalf("acquire b: %v", err)
	}
	leaseB.Release()
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("acquire b took %s, want bounded retry", elapsed)
	}
}

func TestEvictionRetryClampsToRemainingBudget(t *testing.T) {
	old := evictRetryBudget
	evictRetryBudget = 15 * time.Millisecond
	t.Cleanup(func() { evictRetryBudget = old })

	s, _, a, b := evictRetryFixture(t, 10<<30)
	defer func() {
		_ = s.Stop(context.Background(), a)
		_ = s.Stop(context.Background(), b)
	}()
	_, err := s.Acquire(context.Background(), b)
	var pe *PlacementError
	if !errors.As(err, &pe) || pe.Reason != reasonResourceExhausted {
		t.Fatalf("acquire b error = %v, want resource_exhausted", err)
	}
}

func TestEvictionRetryWaitCanceledByContext(t *testing.T) {
	s, _, a, b := evictRetryFixture(t, 10<<30)
	defer func() {
		_ = s.Stop(context.Background(), a)
		_ = s.Stop(context.Background(), b)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := s.Acquire(ctx, b)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquire b error = %v, want deadline exceeded", err)
	}
}

func TestWaitLeasesZeroZeroTimeout(t *testing.T) {
	ref := "xym/demo:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{})
	s.residents[ref] = &resident{ref: ref, state: residentBusy, leases: 1}
	if s.waitLeasesZeroCancelable(ref, drainReasonIdle, 0) {
		t.Fatal("zero-timeout wait reported leases drained")
	}
}

func TestDrainChildWaitCancelsOnSchedulerEvent(t *testing.T) {
	ref := "xym/demo:1.0.0"
	received := make(chan struct{}, 1)
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case received <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer child.Close()
	proc := &healthServe{fakeServe: fakeServe{ref: ref, endpoint: child.URL}, healthOK: true}
	manager := &Manager{instances: map[string]*instance{ref: {ref: ref, process: proc, healthKnown: true, healthAt: time.Now()}}}
	s := NewScheduler(manager, SchedulerOptions{})
	s.residents[ref] = &resident{ref: ref, state: residentReady, lastUsed: time.Now()}
	type result struct {
		supported bool
		err       error
	}
	done := make(chan result, 1)
	go func() {
		_, supported, err := s.drainChildWait(ref, drainReasonIdle, 5*time.Second)
		done <- result{supported: supported, err: err}
	}()
	select {
	case <-received:
	case <-time.After(time.Second):
		t.Fatal("drain wait request was not sent")
	}
	s.mu.Lock()
	s.drainWaiters[ref] = 1
	s.broadcastLocked()
	s.mu.Unlock()
	select {
	case r := <-done:
		if r.err == nil && r.supported {
			t.Fatal("canceled drain wait reported success")
		}
	case <-time.After(time.Second):
		t.Fatal("drain wait was not canceled by scheduler event")
	}
}

func TestEvictionDoesNotSleepFixedGrace(t *testing.T) {
	a, b := "xym/a:1.0.0", "xym/b:1.0.0"
	manifests := map[string]*manifest.Manifest{
		a: placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 1024}),
		b: placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 1024}),
	}
	launcher := &recordingLauncher{}
	manager := NewManagerWithOptions(launcher, ManagerOptions{Inspect: func(ref string) (BundleInfo, error) {
		return BundleInfo{Name: ref, EngineServe: true, Manifest: manifests[ref]}, nil
	}})
	s := NewScheduler(manager, SchedulerOptions{
		MaxLoaded: 1,
		Inspect: func(ref string) (BundleInfo, error) {
			return BundleInfo{Name: ref, EngineServe: true, Manifest: manifests[ref]}, nil
		},
		Inventory: func(context.Context) DeviceInventory { return twoGPUInventory(28 << 30) },
	})
	defer func() { _ = s.Stop(context.Background(), b) }()
	leaseA, err := s.Acquire(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	leaseA.Release()
	started := time.Now()
	leaseB, err := s.Acquire(context.Background(), b)
	if err != nil {
		t.Fatalf("acquire b after eviction: %v", err)
	}
	leaseB.Release()
	if elapsed := time.Since(started); elapsed >= 220*time.Millisecond {
		t.Fatalf("eviction admission took %s; fixed 300ms grace still present?", elapsed)
	}
}
