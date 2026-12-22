package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
)

type fakeSource struct{}

func (fakeSource) Models(context.Context) ([]modelview.Model, error) {
	return []modelview.Model{{Ref: "xym/demo:1.0.0", CacheKey: "demo/1", BundleCached: true}}, nil
}
func (fakeSource) Storage(context.Context) ([]host.Area, error) {
	return []host.Area{{Name: "models", Bytes: 10}}, nil
}

func TestHealthAndModels(t *testing.T) {
	s := &Server{Source: fakeSource{}}
	h := s.Handler()
	for _, tc := range []struct {
		path string
		key  string
	}{
		{"/health", "status"},
		{"/api/v1/models", "models"},
		{"/api/v1/storage", "areas"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", tc.path, rec.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if _, ok := body[tc.key]; !ok {
			t.Fatalf("%s: missing %q in %s", tc.path, tc.key, rec.Body.String())
		}
	}
}

type fakePuller struct{}

func (fakePuller) Pull(ctx context.Context, ref string, opts host.PullOptions) (host.PullResult, error) {
	if opts.Progress != nil {
		opts.Progress(host.PullEvent{Phase: "resolve", Ref: ref})
		opts.Progress(host.PullEvent{Phase: "done", Ref: ref})
	}
	return host.PullResult{BundleRoot: "/tmp/bundle", Checkpoint: "/tmp/weights"}, nil
}

func TestPreloadJob(t *testing.T) {
	s := newPreloadServer(t, fakePuller{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/preload", strings.NewReader(`{"model":"xym/demo:1.0.0"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var accepted map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	id := accepted["job_id"]
	if id == "" {
		t.Fatal("missing job_id")
	}
	if state := waitJobState(t, s.Jobs, id); state != "done" {
		t.Fatalf("job state=%s", state)
	}
}

type fakeServe struct {
	ref      string
	endpoint string
	stopped  bool
	// healthy blocks Healthy until closed when non-nil (startup in progress).
	healthy    chan struct{}
	healthyErr error
	lastLog    string
}

func (f *fakeServe) Ref() string      { return f.ref }
func (f *fakeServe) Endpoint() string { return f.endpoint }
func (f *fakeServe) PID() int         { return 1234 }
func (f *fakeServe) Healthy(ctx context.Context) error {
	if f.healthy != nil {
		select {
		case <-f.healthy:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.healthyErr
}
func (f *fakeServe) Running() bool              { return !f.stopped }
func (f *fakeServe) LastLog() string            { return f.lastLog }
func (f *fakeServe) Stop(context.Context) error { f.stopped = true; return nil }

type fakeLauncher struct {
	procs []*fakeServe
	err   error
}

func (f *fakeLauncher) Start(_ context.Context, ref string, port int) (ServeProcess, error) {
	if f.err != nil {
		return nil, f.err
	}
	p := &fakeServe{ref: ref, endpoint: fmt.Sprintf("http://127.0.0.1:%d", port)}
	f.procs = append(f.procs, p)
	return p, nil
}

func (f *fakeLauncher) StartWithOptions(ctx context.Context, ref string, opts modelrun.LoadOptions) (ServeProcess, error) {
	return f.Start(ctx, ref, opts.Port)
}

func fakeInspect(string) (BundleInfo, error) { return BundleInfo{}, nil }

func TestLoadRejectsRunOnly(t *testing.T) {
	m := NewManagerWithOptions(&fakeLauncher{}, ManagerOptions{
		Inspect: func(string) (BundleInfo, error) {
			return BundleInfo{Name: "demo", RunOnly: true}, nil
		},
	})
	_, err := m.Load(context.Background(), "xym/demo:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "run-only") {
		t.Fatalf("load error = %v, want run-only", err)
	}
}

func TestLoadUnload(t *testing.T) {
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{Inspect: fakeInspect})
	info, err := m.Load(context.Background(), "xym/demo:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if info.State != "ready" || info.Endpoint == "" {
		t.Fatalf("info = %+v", info)
	}
	if len(m.List()) != 1 {
		t.Fatalf("loaded = %d", len(m.List()))
	}
	if err := m.Unload(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	if !l.procs[0].stopped {
		t.Fatal("serve process was not stopped")
	}
}

func TestManagerCapacity(t *testing.T) {
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{MaxLoaded: 1, Inspect: fakeInspect})
	if _, err := m.Load(context.Background(), "a:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Load(context.Background(), "b:1"); !errors.Is(err, ErrResourceExhausted) {
		t.Fatalf("second load error = %v", err)
	}
	if err := m.Unload(context.Background(), "a:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Load(context.Background(), "b:1"); err != nil {
		t.Fatal(err)
	}
}

func TestLoadReusesResident(t *testing.T) {
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{Inspect: fakeInspect})
	a, err := m.Load(context.Background(), "xym/demo:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Load(context.Background(), "xym/demo:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if a.Endpoint != b.Endpoint || len(l.procs) != 1 {
		t.Fatalf("unexpected reload: a=%+v b=%+v procs=%d", a, b, len(l.procs))
	}
}

func TestGPUStatus(t *testing.T) {
	s := &Server{Source: fakeSource{}, GPU: func(context.Context) ([]gpu.Device, error) {
		return []gpu.Device{{Index: 0, Name: "GPU", MemoryTotal: 1024}}, nil
	}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/gpu", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "GPU") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestResourcesAndLoaded(t *testing.T) {
	s := &Server{Source: fakeSource{}, GPU: func(context.Context) ([]gpu.Device, error) {
		return []gpu.Device{{Index: 0, Name: "GPU", MemoryFree: 1024}}, nil
	}, Manager: NewManager(&fakeLauncher{})}
	for _, path := range []string{"/api/v1/resources", "/api/v1/version"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
	}
}

func TestInferEndpointRemoved(t *testing.T) {
	s := &Server{Source: fakeSource{}}
	req := httptest.NewRequest(http.MethodPost, "/v1/infer", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	// `/v1/infer` is not a host endpoint anymore. Unknown `/v1/*` paths are now
	// custom passthrough, so the request fails model selection before any child
	// is started.
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "model_required") {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAuth(t *testing.T) {
	s := &Server{Source: fakeSource{}, Token: "secret"}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	req.Header.Set("X-Flashcli-Token", "secret")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized status = %d", rec.Code)
	}
}

func TestVRAMAdmission(t *testing.T) {
	m := NewManagerWithOptions(&fakeLauncher{}, ManagerOptions{
		GPU: func(context.Context) ([]gpu.Device, error) {
			return []gpu.Device{{MemoryTotal: 1024 * 1024 * 1024}}, nil
		},
		Inspect: func(string) (BundleInfo, error) { return BundleInfo{MinVRAMMiB: 2048}, nil },
	})
	if _, err := m.Load(context.Background(), "xym/demo:1.0.0"); !errors.Is(err, ErrResourceExhausted) {
		t.Fatalf("load error = %v", err)
	}
}

// The explicit management load is a feasibility check against the largest
// GPU's total VRAM; free VRAM and headroom belong to the scheduler.
func TestVRAMFeasibilityUsesLargestTotal(t *testing.T) {
	cases := []struct {
		name  string
		total int64
		free  int64
		min   int64
		allow bool
	}{
		{name: "no requirement", total: 256 * 1024 * 1024, min: 0, allow: true},
		{name: "exact match", total: 4096 * 1024 * 1024, min: 4096, allow: true},
		{name: "one MiB short", total: 4095 * 1024 * 1024, min: 4096, allow: false},
		{name: "free VRAM does not matter", total: 4096 * 1024 * 1024, free: 0, min: 4096, allow: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			total, free := tc.total, tc.free
			m := NewManagerWithOptions(&fakeLauncher{}, ManagerOptions{
				GPU: func(context.Context) ([]gpu.Device, error) {
					return []gpu.Device{{MemoryTotal: total, MemoryFree: free}}, nil
				},
				Inspect: func(string) (BundleInfo, error) {
					return BundleInfo{MinVRAMMiB: tc.min}, nil
				},
			})
			_, err := m.Load(context.Background(), "xym/demo:1.0.0")
			if tc.allow && err != nil {
				t.Fatalf("expected admission, got %v", err)
			}
			if !tc.allow && !errors.Is(err, ErrResourceExhausted) {
				t.Fatalf("expected ErrResourceExhausted, got %v", err)
			}
		})
	}
}

// A legacy bundle without min_vram_mib that OOMs during load must return the
// reason and tell the bundle author to declare the requirement.
func TestLegacyOOMErrorSuggestsMinVRAM(t *testing.T) {
	launcher := &oomLauncher{}
	m := NewManagerWithOptions(launcher, ManagerOptions{
		Inspect: func(string) (BundleInfo, error) { return BundleInfo{}, nil },
	})
	_, err := m.Load(context.Background(), "xym/demo:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "min_vram_mib") {
		t.Fatalf("error = %v, want min_vram_mib guidance", err)
	}
}

type oomLauncher struct{}

func (oomLauncher) Start(context.Context, string, int) (ServeProcess, error) {
	return &fakeServe{
		ref: "xym/demo:1.0.0", endpoint: "http://127.0.0.1:1", stopped: true,
		healthyErr: errors.New("unhealthy"), lastLog: "CUDA out of memory",
	}, nil
}

func TestManagerUnloadIfLoaded(t *testing.T) {
	m := NewManagerWithOptions(&fakeLauncher{}, ManagerOptions{
		GPU: func(context.Context) ([]gpu.Device, error) {
			return []gpu.Device{{MemoryFree: 16 * 1024 * 1024 * 1024}}, nil
		},
		Inspect: func(string) (BundleInfo, error) { return BundleInfo{}, nil },
	})
	if handled, err := m.UnloadIfLoaded(context.Background(), "xym/demo:1.0.0"); handled || err != nil {
		t.Fatalf("unknown ref: handled=%v err=%v", handled, err)
	}
	if _, err := m.Load(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	if handled, err := m.UnloadIfLoaded(context.Background(), "xym/demo:1.0.0"); !handled || err != nil {
		t.Fatalf("loaded ref: handled=%v err=%v", handled, err)
	}
	if loaded, _ := m.Slots(); loaded != 0 {
		t.Fatalf("slot not freed: loaded = %d", loaded)
	}
}

// A child that died outside the Manager must not be reused: Load starts a
// fresh process, and List stops advertising it.
func TestManagerDropsDeadInstances(t *testing.T) {
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{Inspect: fakeInspect})
	if _, err := m.Load(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	l.procs[0].stopped = true
	if _, err := m.Load(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	if len(l.procs) != 2 {
		t.Fatalf("processes = %d, want 2 (dead instance was reused)", len(l.procs))
	}
	l.procs[1].stopped = true
	if got := m.List(); len(got) != 0 {
		t.Fatalf("List = %+v, want no dead instance", got)
	}
}

// Two applications using the same bundle share one process; it stops only when
// the last owner releases it.
func TestManagerSharedModelStaysUntilLastOwner(t *testing.T) {
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{Inspect: fakeInspect})
	if _, err := m.LoadFor(context.Background(), "xym/demo:1.0.0", "app:a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoadFor(context.Background(), "xym/demo:1.0.0", "app:b"); err != nil {
		t.Fatal(err)
	}
	if len(l.procs) != 1 {
		t.Fatalf("processes = %d, want 1 shared", len(l.procs))
	}
	handled, err := m.ReleaseFor(context.Background(), "xym/demo:1.0.0", "app:a")
	if !handled || err != nil {
		t.Fatalf("release a: handled=%v err=%v", handled, err)
	}
	if l.procs[0].stopped {
		t.Fatal("model stopped while app:b still owns it")
	}
	if loaded, _ := m.Slots(); loaded != 1 {
		t.Fatalf("loaded = %d, want 1", loaded)
	}
	handled, err = m.ReleaseFor(context.Background(), "xym/demo:1.0.0", "app:b")
	if !handled || err != nil {
		t.Fatalf("release b: handled=%v err=%v", handled, err)
	}
	if !l.procs[0].stopped {
		t.Fatal("last owner did not stop the model")
	}
	if loaded, _ := m.Slots(); loaded != 0 {
		t.Fatalf("loaded = %d, want 0", loaded)
	}
}

// A model loaded from the model page is not unloaded when an app that reused it
// stops; the model page unload is the explicit override.
func TestManagerModelPageOwnership(t *testing.T) {
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{Inspect: fakeInspect})
	if _, err := m.Load(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoadFor(context.Background(), "xym/demo:1.0.0", "app:a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReleaseFor(context.Background(), "xym/demo:1.0.0", "app:a"); err != nil {
		t.Fatal(err)
	}
	if l.procs[0].stopped {
		t.Fatal("model page instance stopped by an app release")
	}
	if err := m.Unload(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	if !l.procs[0].stopped {
		t.Fatal("model page unload did not stop the model")
	}
}

// The app launcher must record the owner from the request context so stopping
// one app does not release a model another app still uses.
func TestManagerClaimOnlyForResidentModels(t *testing.T) {
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{Inspect: fakeInspect})
	if m.Claim("xym/demo:1.0.0", "app:a") {
		t.Fatal("claimed a model that is not resident")
	}
	if len(l.procs) != 0 {
		t.Fatalf("claim started %d processes", len(l.procs))
	}
	if _, err := m.LoadFor(context.Background(), "xym/demo:1.0.0", "app:a"); err != nil {
		t.Fatal(err)
	}
	if !m.Claim("xym/demo:1.0.0", "app:b") {
		t.Fatal("claim on a resident model failed")
	}
	if _, err := m.ReleaseFor(context.Background(), "xym/demo:1.0.0", "app:a"); err != nil {
		t.Fatal(err)
	}
	if l.procs[0].stopped {
		t.Fatal("model stopped while claim owner app:b is present")
	}
}

// A model-page load is persisted and restored by the next daemon; app-only
// models are restored from the app registry instead.
func TestManagerRestoresModelPageState(t *testing.T) {
	state := filepath.Join(t.TempDir(), "models.json")
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{Inspect: fakeInspect, StatePath: state})
	if _, err := m.Load(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoadFor(context.Background(), "app:1", "app:a"); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), "xym/demo:1.0.0") {
		t.Fatalf("model-page ref not persisted: %s", blob)
	}
	if strings.Contains(string(blob), "app:1") {
		t.Fatalf("app-owned model must not be persisted as a model-page load: %s", blob)
	}

	l2 := &fakeLauncher{}
	m2 := NewManagerWithOptions(l2, ManagerOptions{Inspect: fakeInspect, StatePath: state})
	if errs := m2.RestoreModels(context.Background()); len(errs) != 0 {
		t.Fatalf("restore errors: %v", errs)
	}
	if _, ok := m2.Endpoint("xym/demo:1.0.0"); !ok {
		t.Fatal("xym/demo:1.0.0 not restored")
	}
	if len(l2.procs) != 1 {
		t.Fatalf("restored processes = %d, want 1", len(l2.procs))
	}
	if err := m2.Unload(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	blob, _ = os.ReadFile(state)
	if strings.Contains(string(blob), "xym/demo:1.0.0") {
		t.Fatalf("unload did not persist: %s", blob)
	}
}

// A failed restore keeps the saved intent so the next start can retry.
func TestManagerRestoreKeepsFailedModels(t *testing.T) {
	state := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(state, []byte(`{"models":["ok:1","bad:1"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManagerWithOptions(&fakeLauncher{}, ManagerOptions{
		StatePath: state,
		Inspect: func(refStr string) (BundleInfo, error) {
			if refStr == "bad:1" {
				return BundleInfo{}, errors.New("boom")
			}
			return BundleInfo{}, nil
		},
	})
	errs := m.RestoreModels(context.Background())
	if len(errs) != 1 {
		t.Fatalf("restore errors = %v, want one", errs)
	}
	blob, _ := os.ReadFile(state)
	if !strings.Contains(string(blob), "ok:1") || !strings.Contains(string(blob), "bad:1") {
		t.Fatalf("saved intent changed after a partial restore: %s", blob)
	}
}

// Re-syncing a cached version passes Force to the puller; a loaded model must
// be unloaded first.
func TestPreloadForceAndBusy(t *testing.T) {
	p := &capturePuller{}
	s := newPreloadServer(t, p)
	h := s.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/preload", strings.NewReader(`{"model":"xym/demo:1.0.0","force":true}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(2 * time.Second)
	for !p.hasForce() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !p.hasForce() {
		t.Fatal("preload did not receive force")
	}

	m := NewManagerWithOptions(&fakeLauncher{}, ManagerOptions{Inspect: fakeInspect})
	if _, err := m.Load(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	s.Manager = m
	req = httptest.NewRequest(http.MethodPost, "/api/v1/models/preload", strings.NewReader(`{"model":"xym/demo:1.0.0","force":true}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("loaded model force preload status = %d, want 409", rec.Code)
	}
}

type capturePuller struct {
	mu    sync.Mutex
	force bool
}

func (p *capturePuller) hasForce() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.force
}

func (p *capturePuller) Pull(ctx context.Context, ref string, opts host.PullOptions) (host.PullResult, error) {
	p.mu.Lock()
	p.force = opts.Force
	p.mu.Unlock()
	if opts.Progress != nil {
		opts.Progress(host.PullEvent{Phase: "done", Ref: ref})
	}
	return host.PullResult{BundleRoot: "/tmp/bundle", Checkpoint: "/tmp/weights"}, nil
}

func TestInspectBundleVRAM(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(dir, "flashcli-bundle.json"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := inspectBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.MinVRAMMiB != 8192 {
		t.Fatalf("MinVRAMMiB = %d", info.MinVRAMMiB)
	}
}

func TestBuildSchedulerAppliesIdleOverride(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	s := &Server{}
	s.buildScheduler()
	if got := s.Scheduler.IdleStopSeconds(); got != 600 {
		t.Fatalf("default idle stop = %d, want 600", got)
	}
	thirty := 30
	if err := saveSettingsOverride(settingsOverride{IdleStopSeconds: &thirty}); err != nil {
		t.Fatal(err)
	}
	s.buildScheduler()
	if got := s.Scheduler.IdleStopSeconds(); got != 30 {
		t.Fatalf("override idle stop = %d, want 30", got)
	}
	zero := 0
	if err := saveSettingsOverride(settingsOverride{IdleStopSeconds: &zero}); err != nil {
		t.Fatal(err)
	}
	s.buildScheduler()
	if got := s.Scheduler.IdleStopSeconds(); got != 0 {
		t.Fatalf("disabled idle stop = %d, want 0", got)
	}
}

func TestBuildSchedulerAppliesMaxLoadedOverride(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	two := 2
	if err := saveSettingsOverride(settingsOverride{MaxLoaded: &two}); err != nil {
		t.Fatal(err)
	}
	s := &Server{Manager: NewManager(nil)}
	s.buildScheduler()
	if _, got := s.Manager.Slots(); got != 2 {
		t.Fatalf("manager max_loaded = %d, want 2", got)
	}
	if got := s.Scheduler.MaxLoaded(); got != 2 {
		t.Fatalf("scheduler max_loaded = %d, want 2", got)
	}
}

type deviceRecordingCatalog struct {
	reported chan flashhub.DeviceReport
}

func (*deviceRecordingCatalog) ListModels(context.Context, string, string, int, string, int, int) ([]flashhub.Repository, int, int, error) {
	return nil, 0, 0, nil
}

func (*deviceRecordingCatalog) GetModel(context.Context, string, string, string, string, string) (flashhub.Repository, error) {
	return flashhub.Repository{}, nil
}

func (*deviceRecordingCatalog) ListTags(context.Context) ([]flashhub.Tag, error) {
	return nil, nil
}

func (c *deviceRecordingCatalog) PutDevice(_ context.Context, _ string, report flashhub.DeviceReport) error {
	c.reported <- report
	return nil
}

func TestPatchLicenseTriggersDeviceReport(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_LICENSE_CODE", "")
	t.Setenv("FLASHCLI_HARDWARE_VENDOR", "ASUSTeK COMPUTER INC.")
	t.Setenv("FLASHCLI_HARDWARE_MODEL", "ESC4000A-E10")
	t.Setenv("FLASHCLI_HARDWARE_SERIAL", "SRV-ASUS-9001")
	catalog := &deviceRecordingCatalog{reported: make(chan flashhub.DeviceReport, 4)}
	s := &Server{
		Addr:        "127.0.0.1:8790",
		DeviceID:    "flc_test",
		Catalog:     catalog,
		LicenseCode: "FH-CONFIG-0001",
	}
	s.buildScheduler()
	patch := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}
	if rec := patch(`{"flashhub":{"license_code":" FH-RUNTIME-0001 "}}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH license_code = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case report := <-catalog.reported:
		if report.LicenseCode != "FH-RUNTIME-0001" || report.Payload()["license_code"] != "FH-RUNTIME-0001" {
			t.Fatalf("reported license_code = %q payload=%v", report.LicenseCode, report.Payload())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PATCH license_code did not trigger a device report")
	}
	if rec := patch(`{"flashhub":{"license_code":""}}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH clear license_code = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case report := <-catalog.reported:
		if report.LicenseCode != "" {
			t.Fatalf("cleared report license_code = %q", report.LicenseCode)
		}
		if _, ok := report.Payload()["license_code"]; ok {
			t.Fatalf("cleared report still has license_code: %v", report.Payload())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("clearing license_code did not trigger a device report")
	}
}

func TestSettingsAPI(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	s := &Server{Addr: "127.0.0.1:8790"}
	s.buildScheduler()
	call := func(method, body string) *httptest.ResponseRecorder {
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, "/api/v1/settings", reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}
	rec := call(http.MethodGet, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rec.Code)
	}
	for _, key := range []string{`"mirror"`, `"scheduler"`, `"server"`, `"paths"`, `"writable"`} {
		if !strings.Contains(rec.Body.String(), key) {
			t.Fatalf("GET settings missing %s: %s", key, rec.Body.String())
		}
	}

	if rec := call(http.MethodPatch, `{"mirror":{"enabled":true}}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH enable status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, ""); !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("GET after enable = %s", rec.Body.String())
	}
	if rec := call(http.MethodPatch, `{"mirror":{"enabled":false}}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH disable status = %d: %s", rec.Code, rec.Body.String())
	}

	if rec := call(http.MethodPatch, `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH empty status = %d, want 400", rec.Code)
	}
	if rec := call(http.MethodPatch, `{"scheduler":{"queue_max":4}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH read-only scheduler status = %d, want 400", rec.Code)
	}
	if rec := call(http.MethodPatch, `{"scheduler":{"max_loaded":2}}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH max_loaded status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(call(http.MethodGet, "").Body.String(), `"max_loaded":2`) {
		t.Fatalf("GET after max_loaded = %s", call(http.MethodGet, "").Body.String())
	}
	if got := s.Scheduler.MaxLoaded(); got != 2 {
		t.Fatalf("scheduler max_loaded = %d, want 2", got)
	}
	if rec := call(http.MethodPatch, `{"scheduler":{"max_loaded":-1}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH negative max_loaded status = %d, want 400", rec.Code)
	}
	if rec := call(http.MethodPatch, `{"scheduler":{}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH empty scheduler status = %d, want 400", rec.Code)
	}

	if rec := call(http.MethodPatch, `{"scheduler":{"idle_stop_seconds":30}}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH idle status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(call(http.MethodGet, "").Body.String(), `"idle_stop_seconds":30`) {
		t.Fatalf("GET after idle stop = %s", call(http.MethodGet, "").Body.String())
	}
	if s.IdleStopSeconds != 30 {
		t.Fatalf("IdleStopSeconds = %d, want 30", s.IdleStopSeconds)
	}
	rec = call(http.MethodPatch, `{"scheduler":{"idle_stop_seconds":0}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH idle disable status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"idle_stop_seconds":0`) {
		t.Fatalf("disabled idle payload = %s", rec.Body.String())
	}
	if rec := call(http.MethodPatch, `{"scheduler":{"idle_stop_seconds":-1}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH negative idle status = %d, want 400", rec.Code)
	}
	rec = call(http.MethodPatch, `{"flashhub":{"license_code":"  FH-RUNTIME-0001  "}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH license_code status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "FH-RUNTIME-0001") || !strings.Contains(rec.Body.String(), `"license_code_set":true`) ||
		!strings.Contains(rec.Body.String(), `"license_code_masked":"****0001"`) {
		t.Fatalf("license_code settings response = %s", rec.Body.String())
	}
	if got := s.licenseCode(); got != "FH-RUNTIME-0001" {
		t.Fatalf("runtime licenseCode = %q", got)
	}
	if rec := call(http.MethodPatch, `{"flashhub":{"license_code":12}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH non-string license_code status = %d, want 400", rec.Code)
	}
	if rec := call(http.MethodPatch, `{"flashhub":{"license_code":null}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH null license_code status = %d, want 400", rec.Code)
	}
	if got := s.licenseCode(); got != "FH-RUNTIME-0001" {
		t.Fatalf("null license_code changed the active code to %q", got)
	}
	if rec := call(http.MethodPatch, `{"flashhub":{"other":"x"}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH unknown flashhub field status = %d, want 400", rec.Code)
	}
	if rec := call(http.MethodPatch, `{"flashhub":{}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH empty flashhub status = %d, want 400", rec.Code)
	}
	rec = call(http.MethodPatch, `{"flashhub":{"license_code":""}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"license_code_set":false`) ||
		!strings.Contains(rec.Body.String(), `"license_code_masked":""`) {
		t.Fatalf("PATCH clear license_code = %d: %s", rec.Code, rec.Body.String())
	}
	if got := s.licenseCode(); got != "" {
		t.Fatalf("cleared runtime licenseCode = %q", got)
	}
	if override, ok := loadSettingsOverride(); !ok || override.IdleStopSeconds == nil || *override.IdleStopSeconds != 0 {
		t.Fatalf("persisted idle override = %+v ok=%v", override, ok)
	}
	if override, _ := loadSettingsOverride(); override.MaxLoaded == nil || *override.MaxLoaded != 2 {
		t.Fatalf("persisted max_loaded override = %+v", override)
	}
	if override, _ := loadSettingsOverride(); override.LicenseCode == nil || *override.LicenseCode != "" {
		t.Fatalf("persisted cleared license_code override = %+v", override)
	}
}

func TestLicenseSettingsOverridePersistsAndShadowsConfigEnv(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_LICENSE_CODE", "FH-ENV-0001")
	s := &Server{Addr: "127.0.0.1:8790", LicenseCode: "FH-CONFIG-0001"}
	s.buildScheduler()
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}
	if rec := call(`{"flashhub":{"license_code":" FH-RUNTIME-0001 "}}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH license_code = %d: %s", rec.Code, rec.Body.String())
	}
	if got := s.licenseCode(); got != "FH-RUNTIME-0001" {
		t.Fatalf("runtime licenseCode = %q", got)
	}

	restarted := &Server{LicenseCode: "FH-CONFIG-0001"}
	restarted.buildScheduler()
	if got := restarted.licenseCode(); got != "FH-RUNTIME-0001" {
		t.Fatalf("persisted licenseCode = %q", got)
	}
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	getRec := httptest.NewRecorder()
	restarted.Handler().ServeHTTP(getRec, getReq)
	if strings.Contains(getRec.Body.String(), "FH-RUNTIME-0001") || !strings.Contains(getRec.Body.String(), `"license_code_set":true`) {
		t.Fatalf("GET settings leaked or lost license state: %s", getRec.Body.String())
	}

	if rec := call(`{"flashhub":{"license_code":""}}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH clear license_code = %d: %s", rec.Code, rec.Body.String())
	}
	if got := s.licenseCode(); got != "" {
		t.Fatalf("cleared override fell back to %q", got)
	}
	restarted = &Server{LicenseCode: "FH-CONFIG-0001"}
	restarted.buildScheduler()
	if got := restarted.licenseCode(); got != "" {
		t.Fatalf("persisted cleared override fell back to %q", got)
	}
	if override, ok := loadSettingsOverride(); !ok || override.LicenseCode == nil || *override.LicenseCode != "" {
		t.Fatalf("persisted license override = %+v ok=%v", override, ok)
	}
}
