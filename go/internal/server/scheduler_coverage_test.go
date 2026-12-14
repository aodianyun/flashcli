package server

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/manifest"
)

func TestSchedulerDefaultsAndNilManager(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{IdleStopSeconds: -5, VRAMHeadroomMiB: -1})
	if s.opts.IdleStopSeconds != 600 {
		t.Fatalf("idle default = %d, want 600", s.opts.IdleStopSeconds)
	}
	if s.opts.VRAMHeadroomMiB != 0 {
		t.Fatalf("headroom = %d, want 0", s.opts.VRAMHeadroomMiB)
	}
	if s.opts.Inventory == nil || s.opts.Inspect == nil {
		t.Fatal("default hooks were not installed")
	}
	if _, err := s.Acquire(context.Background(), "a:1"); err == nil || !strings.Contains(err.Error(), "no model manager") {
		t.Fatalf("nil-manager acquire = %v", err)
	}
	if err := s.Stop(context.Background(), "a:1"); err != nil {
		t.Fatalf("nil-manager stop = %v", err)
	}
	s.releaseManager("a:1")
	s.emit("ignored", nil)
	if s.Busy("a:1") || s.Resident("a:1") || !s.Drained("a:1") {
		t.Fatal("unknown ref should be idle and absent")
	}
	if got := s.ActiveRequests("a:1"); got != 0 {
		t.Fatalf("active requests = %d", got)
	}
	if len(s.States()) != 0 {
		t.Fatalf("states = %+v", s.States())
	}
	snap := s.Snapshot()
	if len(snap.Reservations) != 0 || len(snap.Queue) != 0 || snap.Waiters != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.Start(ctx)
	s.Shutdown(context.Background())
}

func TestSchedulerAcquireInspectAndContextErrors(t *testing.T) {
	launcher := &recordingLauncher{}
	refStr := "a:1"
	appRef := "app:1"
	s := newTestScheduler(t, launcher,
		map[string]*manifest.Manifest{refStr: gpuManifest(t), appRef: gpuManifest(t)},
		twoGPUInventory(28<<30), SchedulerOptions{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Acquire(ctx, refStr); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled acquire = %v", err)
	}
	if _, err := s.Acquire(context.Background(), "missing:1"); err == nil || !strings.Contains(err.Error(), "unknown ref") {
		t.Fatalf("inspect error = %v", err)
	}

	// A manifest-less bundle (legacy/test double) gets a placement plan with
	// no device constraint instead of a fabricated GPU reservation.
	s.mu.Lock()
	plan, err := s.planLocked("legacy:1", BundleInfo{}, DeviceInventory{})
	s.mu.Unlock()
	if err != nil || len(plan.Devices) != 0 || len(plan.Env) != 0 {
		t.Fatalf("legacy plan = %+v err=%v", plan, err)
	}

	// Manager slots that are owned by an app/page still count toward
	// max_loaded, even when the scheduler has no resident for them.
	s.manager.LoadFor(context.Background(), appRef, "app")
	s.opts.MaxLoaded = 1
	s.mu.Lock()
	_, err = s.planLocked("b:1", BundleInfo{}, DeviceInventory{})
	s.mu.Unlock()
	var pe *PlacementError
	if !errors.As(err, &pe) || pe.Code != "no_placement" {
		t.Fatalf("slot accounting error = %v", err)
	}
	_, _ = s.manager.ReleaseFor(context.Background(), appRef, "app")
}

func TestSchedulerStopResidentGuardsAndLeaseRelease(t *testing.T) {
	launcher := &recordingLauncher{}
	refStr := "a:1"
	s := newTestScheduler(t, launcher,
		map[string]*manifest.Manifest{refStr: gpuManifest(t)},
		twoGPUInventory(28<<30), SchedulerOptions{})
	defer s.Stop(context.Background(), refStr)

	s.stopResident("missing:1")

	lease, err := s.Acquire(context.Background(), refStr)
	if err != nil {
		t.Fatal(err)
	}
	s.stopResident(refStr)
	if !s.Resident(refStr) {
		t.Fatal("busy resident was stopped by a scheduler guard")
	}

	s.mu.Lock()
	s.residents[refStr].state = residentStopping
	s.mu.Unlock()
	s.stopResident(refStr)
	if !s.Resident(refStr) {
		t.Fatal("already-stopping resident was removed twice")
	}

	lease.Release()
	s.mu.Lock()
	s.residents[refStr].state = residentReady
	s.residents[refStr].lastUsed = time.Now().Add(-time.Hour)
	s.mu.Unlock()
	s.stopResident(refStr)
	if s.Resident(refStr) {
		t.Fatal("idle resident was not stopped")
	}
}

func TestSchedulerStartResidentCreatesOrphanRecord(t *testing.T) {
	launcher := &recordingLauncher{}
	refStr := "orphan:1"
	s := newTestScheduler(t, launcher,
		map[string]*manifest.Manifest{refStr: gpuManifest(t)},
		twoGPUInventory(28<<30), SchedulerOptions{})

	call := &startCall{done: make(chan struct{})}
	s.startResident(context.Background(), refStr, placementPlan{}, call)
	select {
	case <-call.done:
	case <-time.After(3 * time.Second):
		t.Fatal("startResident did not publish")
	}
	if call.err != nil {
		t.Fatalf("start err = %v", call.err)
	}
	if info := s.States()[refStr]; info.State != residentReady {
		t.Fatalf("orphan state = %+v", info)
	}
	s.stopResident(refStr)
}

func TestSchedulerPlacementQueueAccountingMultipleWaiters(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{QueueMax: 0})
	s.mu.Lock()
	if _, err := s.enqueueLocked("b:1"); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	if _, err := s.enqueueLocked("a:1"); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	if _, err := s.enqueueLocked("a:1"); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.mu.Unlock()

	snap := s.Snapshot()
	if snap.Waiters != 3 || len(snap.Queue) != 2 || snap.Queue[0] != "a:1" || snap.Queue[1] != "b:1" {
		t.Fatalf("queue snapshot = %+v", snap)
	}

	s.leaveQueue("a:1")
	s.leaveQueue("a:1")
	s.leaveQueue("b:1")
	s.leaveQueue("b:1")
	if snap := s.Snapshot(); snap.Waiters != 0 || len(snap.Queue) != 0 {
		t.Fatalf("drained queue = %+v", snap)
	}
}

func TestSchedulerReapBranchesAndLRU(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{IdleStopSeconds: 1})
	s.opts.IdleStopSeconds = 0
	s.reap()

	now := time.Now()
	s.residents["zero"] = &resident{ref: "zero", state: residentReady, lastUsed: time.Time{}}
	s.residents["busy"] = &resident{ref: "busy", state: residentBusy, leases: 1, lastUsed: now.Add(-time.Hour)}
	s.residents["old"] = &resident{ref: "old", state: residentReady, lastUsed: now.Add(-time.Hour)}
	s.residents["fresh"] = &resident{ref: "fresh", state: residentReady, lastUsed: now}
	s.opts.IdleStopSeconds = 1

	s.mu.Lock()
	if ref, ok := s.lruIdleLocked("old"); !ok || ref != "zero" {
		t.Fatalf("lru excluding old = %q ok=%v", ref, ok)
	}
	if ref, ok := s.lruIdleLocked("missing"); !ok || ref != "zero" {
		t.Fatalf("lru missing exclude = %q ok=%v", ref, ok)
	}
	if got := s.activeCountLocked(); got != 4 {
		t.Fatalf("active count = %d", got)
	}
	if !s.hasActiveLocked() || !s.hasIdleLocked() {
		t.Fatal("active/idle predicates disagree with the fixture")
	}
	s.mu.Unlock()

	s.reap()
	if _, ok := s.residents["zero"]; !ok {
		t.Fatal("zero last-used resident was reaped")
	}
	if _, ok := s.residents["busy"]; !ok {
		t.Fatal("busy resident was reaped")
	}
	if _, ok := s.residents["fresh"]; !ok {
		t.Fatal("fresh resident was reaped")
	}
	if _, ok := s.residents["old"]; ok {
		t.Fatal("idle resident was not reaped")
	}
}

func TestSchedulerReservedInventoryClamp(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{})
	inv := DeviceInventory{Devices: []DeviceInfo{{
		ID: "0", Kind: "cuda", MemoryFreeBytes: 1024 * 1024,
	}}}
	s.residents["starting"] = &resident{
		ref: "starting", state: residentStarting, devices: []string{"0"}, vramMiB: 2,
	}
	s.residents["ready"] = &resident{
		ref: "ready", state: residentReady, devices: []string{"0"}, vramMiB: 8,
	}
	s.residents["none"] = &resident{ref: "none", state: residentStarting, vramMiB: 0}

	s.mu.Lock()
	got := s.reservedInventoryLocked(inv)
	s.mu.Unlock()
	if len(got.Devices) != 1 || got.Devices[0].MemoryFreeBytes != 0 {
		t.Fatalf("reserved inventory = %+v", got)
	}
	if inv.Devices[0].MemoryFreeBytes != 1024*1024 {
		t.Fatal("reserved inventory mutated the original")
	}
}

func TestPlacementErrorAndEmit(t *testing.T) {
	if got := (&PlacementError{Code: "no_placement"}).Error(); got != "no_placement" {
		t.Fatalf("error = %q", got)
	}
	if got := (&PlacementError{Code: "no_placement", Reason: "resource_exhausted"}).Error(); got != "no_placement: resource_exhausted" {
		t.Fatalf("error = %q", got)
	}

	s := NewScheduler(nil, SchedulerOptions{})
	s.emit("nil", nil)
	var gotEvent string
	var gotData map[string]any
	s.opts.Notify = func(event string, data map[string]any) {
		gotEvent, gotData = event, data
	}
	s.emit("resident_started", map[string]any{"model": "a:1"})
	if gotEvent != "resident_started" || gotData["model"] != "a:1" {
		t.Fatalf("emit = %q %v", gotEvent, gotData)
	}
}

func TestSchedulerHasActiveAndEvictIdleNoOps(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{})
	s.residents["ready"] = &resident{ref: "ready", state: residentReady}
	s.residents["stopped"] = &resident{ref: "stopped", state: residentStopped}
	s.mu.Lock()
	if s.hasActiveLocked() {
		s.mu.Unlock()
		t.Fatal("ready/stopped residents counted as active")
	}
	s.mu.Unlock()
	if s.evictIdle("ready") {
		t.Fatal("evicted with no idle resident")
	}

	s.mu.Lock()
	s.residents["starting"] = &resident{ref: "starting", state: residentStarting}
	if !s.hasActiveLocked() {
		s.mu.Unlock()
		t.Fatal("starting resident not active")
	}
	s.mu.Unlock()
}

func TestSchedulerDefaultInventoryAndStoppingWait(t *testing.T) {
	refStr := "a:1"
	s := newTestScheduler(t, &recordingLauncher{},
		map[string]*manifest.Manifest{refStr: gpuManifest(t)},
		twoGPUInventory(28<<30), SchedulerOptions{})
	_ = NewScheduler(nil, SchedulerOptions{}).opts.Inventory(context.Background())
	s.residents[refStr] = &resident{ref: refStr, state: residentStopping}
	stopErr := errors.New("stop failed")
	s.stopping[refStr] = &startCall{done: make(chan struct{}), err: stopErr}
	close(s.stopping[refStr].done)
	if _, err := s.Acquire(context.Background(), refStr); !errors.Is(err, stopErr) {
		t.Fatalf("stopping acquire = %v", err)
	}

	s.residents[refStr].state = residentStarting
	s.starting[refStr] = &startCall{done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Acquire(ctx, refStr); !errors.Is(err, context.Canceled) {
		t.Fatalf("starting acquire cancel = %v", err)
	}
}

func TestSchedulerWaitWhileStartingCancelled(t *testing.T) {
	refStr := "wait:1"
	s := newTestScheduler(t, &recordingLauncher{},
		map[string]*manifest.Manifest{refStr: gpuManifest(t)},
		twoGPUInventory(28<<30), SchedulerOptions{})
	s.residents[refStr] = &resident{ref: refStr, state: residentStarting}
	call := &startCall{done: make(chan struct{})}
	s.starting[refStr] = call

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := s.Acquire(ctx, refStr)
		errc <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting acquire = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiting acquire did not return")
	}
	close(call.done)
}

func TestSchedulerPlanResourceIdleEviction(t *testing.T) {
	refStr := "b:1"
	s := newTestScheduler(t, &recordingLauncher{},
		map[string]*manifest.Manifest{refStr: gpuManifest(t)},
		singleGPUInventory(1<<20), SchedulerOptions{VRAMHeadroomMiB: 512})
	s.residents["a:1"] = &resident{ref: "a:1", state: residentReady, lastUsed: time.Now()}

	info, err := s.opts.Inspect(refStr)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	_, err = s.planLocked(refStr, info, s.opts.Inventory(context.Background()))
	s.mu.Unlock()
	if !errors.Is(err, errNeedEviction) {
		t.Fatalf("resource plan = %v, want errNeedEviction", err)
	}
}

func TestSchedulerMultiGPUAndCPUDisabled(t *testing.T) {
	refStr := "multi:1"
	multi := placementManifest(t, []string{
		"sm89-cu124-linux-x86_64-py312",
		"sm120-cu124-linux-x86_64-py312",
	}, map[string]any{"min_vram_mib": 1024, "gpu_count": 2})
	launcher := &recordingLauncher{}
	s := newTestScheduler(t, launcher,
		map[string]*manifest.Manifest{refStr: multi},
		twoGPUInventory(28<<30), SchedulerOptions{VRAMHeadroomMiB: 512})
	lease, err := s.Acquire(context.Background(), refStr)
	if err != nil {
		t.Fatalf("multi-gpu acquire: %v", err)
	}
	env := strings.Join(launcher.env(refStr), ",")
	if !strings.Contains(env, "CUDA_VISIBLE_DEVICES=0,1") {
		t.Fatalf("multi-gpu env = %v", launcher.env(refStr))
	}
	lease.Release()
	s.stopResident(refStr)

	cpuRef := "cpu:1"
	cpu := placementManifest(t, []string{"cpu-linux-x86_64-py312"}, nil)
	s2 := newTestScheduler(t, &recordingLauncher{},
		map[string]*manifest.Manifest{cpuRef: cpu},
		twoGPUInventory(28<<30), SchedulerOptions{CPUDisabled: true})
	_, err = s2.Acquire(context.Background(), cpuRef)
	var pe *PlacementError
	if !errors.As(err, &pe) || pe.Reason != reasonNoCompatibleRuntime {
		t.Fatalf("cpu disabled = %v", err)
	}
}

func TestSchedulerStopRacingStartIsDeterministic(t *testing.T) {
	launcher := &recordingLauncher{}
	refStr := "race:1"
	s := newTestScheduler(t, launcher,
		map[string]*manifest.Manifest{refStr: gpuManifest(t)},
		twoGPUInventory(28<<30), SchedulerOptions{})

	stopCall := &startCall{done: make(chan struct{})}
	s.mu.Lock()
	s.stopping[refStr] = stopCall
	s.mu.Unlock()

	call := &startCall{done: make(chan struct{})}
	s.startResident(context.Background(), refStr, placementPlan{}, call)
	if call.err == nil || !strings.Contains(call.err.Error(), "stopped during start") {
		t.Fatalf("race start err = %v", call.err)
	}
	select {
	case <-stopCall.done:
	default:
		t.Fatal("stop waiter was not closed")
	}
	if s.Resident(refStr) {
		t.Fatal("race start left a resident")
	}
}

func TestSchedulerPlanIdleEvictionAndSnapshotSort(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{MaxLoaded: 1})
	s.residents["b:1"] = &resident{ref: "b:1", state: residentReady, lastUsed: time.Now()}
	s.residents["a:1"] = &resident{ref: "a:1", state: residentReady, lastUsed: time.Now()}

	s.mu.Lock()
	_, err := s.planLocked("c:1", BundleInfo{}, DeviceInventory{})
	s.mu.Unlock()
	if !errors.Is(err, errNeedEviction) {
		t.Fatalf("idle plan = %v, want errNeedEviction", err)
	}
	snap := s.Snapshot()
	if len(snap.Reservations) != 2 || snap.Reservations[0].Ref != "a:1" || snap.Reservations[1].Ref != "b:1" {
		t.Fatalf("snapshot order = %+v", snap.Reservations)
	}
}

func TestSchedulerShutdownHonorsContext(t *testing.T) {
	launcher := &gatewayLauncher{
		endpoint:     "http://127.0.0.1:1",
		blockHealthy: make(chan struct{}),
	}
	refStr := "shutdown:1"
	s := newTestScheduler(t, launcher,
		map[string]*manifest.Manifest{refStr: gpuManifest(t)},
		twoGPUInventory(28<<30), SchedulerOptions{})

	errc := make(chan error, 1)
	go func() {
		_, err := s.Acquire(context.Background(), refStr)
		errc <- err
	}()
	waitUntil(t, 3*time.Second, "starting", func() bool {
		return s.States()[refStr].State == residentStarting
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.Shutdown(ctx)
	close(launcher.blockHealthy)
	select {
	case <-errc:
	case <-time.After(3 * time.Second):
		t.Fatal("acquire did not finish after shutdown")
	}
}

func TestSchedulerLeaseNilAndDoubleRelease(t *testing.T) {
	var nilLease *Lease
	nilLease.Release()
	(&Lease{}).Release()

	s := NewScheduler(nil, SchedulerOptions{})
	l := &Lease{Ref: "a:1", sched: s, res: &resident{ref: "a:1"}}
	l.Release()
	l.Release()
	if got := s.ActiveRequests("a:1"); got != 0 {
		t.Fatalf("active requests = %d", got)
	}
}
