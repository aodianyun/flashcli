package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/apps"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/runtime"
)

type blockingPuller struct {
	mu      sync.Mutex
	calls   int
	started chan struct{}
	release chan struct{}
	err     error
	once    sync.Once
}

func (p *blockingPuller) Pull(ctx context.Context, _ string, _ host.PullOptions) (host.PullResult, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	if p.started != nil {
		p.once.Do(func() { close(p.started) })
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return host.PullResult{}, ctx.Err()
		}
	}
	return host.PullResult{}, p.err
}

func (p *blockingPuller) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func newPreloadServer(t *testing.T, p Puller) *Server {
	t.Helper()
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	return &Server{
		HostOS:   "linux",
		HostArch: "amd64",
		Source:   fakeSource{},
		Catalog:  identityCatalog{},
		Puller:   p,
		Jobs:     NewJobManager(),
		Preload:  newPreloadStore(filepath.Join(t.TempDir(), "preload.json")),
		LogDir:   t.TempDir(),
		Started:  time.Now(),
		Inspect:  func(string) (BundleInfo, error) { return BundleInfo{}, nil },
	}
}

type duplicateRefSource struct{}

func (duplicateRefSource) Models(context.Context) ([]modelview.Model, error) {
	return []modelview.Model{{
		ModelID:       "Qwen/Qwen3-ASR-1.7B",
		BundleRef:     "asr/qwen3_asr:1.0.3",
		Ref:           "asr/qwen3_asr:1.0.3",
		Refs:          []string{"asr/qwen3_asr:1.0.3", "xym/qwen3_asr_17b_rtx:1.0.1"},
		RefStates:     map[string]bool{"asr/qwen3_asr:1.0.3": true, "xym/qwen3_asr_17b_rtx:1.0.1": true},
		BundleCached:  true,
		WeightsCached: true,
	}}, nil
}

func (duplicateRefSource) Storage(context.Context) ([]host.Area, error) { return nil, nil }

// A leftover preload intent for another cached ref of the same model id must
// merge into the single external row, never create a duplicate model row.
func TestModelViewsMergesDuplicateRefState(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	s := &Server{
		Source:  duplicateRefSource{},
		Preload: newPreloadStore(filepath.Join(t.TempDir(), "preload.json")),
	}
	s.preloads().setState("xym/qwen3_asr_17b_rtx:1.0.1", preloadLoading, "job-1")
	models, err := s.Source.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	views := s.modelViews(context.Background(), models)
	if len(views) != 1 {
		t.Fatalf("views = %+v, want one row per model id", views)
	}
	if views[0].ModelID != "Qwen/Qwen3-ASR-1.7B" || views[0].Preload != preloadLoading {
		t.Fatalf("view = %+v, want the duplicate ref state merged as preloading", views[0])
	}
}

// A stale preload intent can outlive its cache and still appear in the model
// view; cleaning it must drop the row instead of reporting "not cached".
func TestCleanDropsStalePreloadIntent(t *testing.T) {
	s := newPreloadServer(t, &blockingPuller{})
	ref := "xym/stale:1.0.0"
	s.preloads().setState(ref, preloadReady, "")
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/clean", `{"models":["`+ref+`"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("clean = %d: %s", rec.Code, rec.Body.String())
	}
	results, _ := body["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("results = %v", body["results"])
	}
	row, _ := results[0].(map[string]any)
	if row["removed"] != true {
		t.Fatalf("stale intent was not removed: %v", row)
	}
	if row["skipped"] != nil && row["skipped"] != "" {
		t.Fatalf("stale intent was skipped: %v", row)
	}
	if got := s.preloads().state(ref); got != preloadAbsent {
		t.Fatalf("preload state = %q, want absent", got)
	}
}

func waitJobState(t *testing.T, jobs *JobManager, id string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := jobs.Get(id)
		if !ok {
			t.Fatalf("job %s not found", id)
		}
		j.mu.Lock()
		state := j.State
		j.mu.Unlock()
		if state == "done" || state == "failed" || state == "canceled" {
			return state
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish", id)
	return ""
}

func findModel(t *testing.T, body map[string]any, refStr string) map[string]any {
	t.Helper()
	models, ok := body["models"].([]any)
	if !ok {
		t.Fatalf("models = %v", body["models"])
	}
	for _, raw := range models {
		m, ok := raw.(map[string]any)
		if ok && m["model"] == refStr {
			return m
		}
	}
	return nil
}

func TestPreloadRerunsWhenStoredReadyIsStale(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	refStr := "flashcli-bundle/demo:1.0.0"
	s.Source = incompleteSource{ref: refStr}
	s.Preload.setState(refStr, preloadReady, "")
	h := s.Handler()

	rec, body := call(t, h, http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stale ready preload = %d: %s", rec.Code, rec.Body.String())
	}
	jobID, _ := body["job_id"].(string)
	if jobID == "" {
		t.Fatalf("stale ready preload returned no job: %v", body)
	}
	<-p.started
	close(p.release)
	if state := waitJobState(t, s.Jobs, jobID); state != "done" {
		t.Fatalf("job state = %s", state)
	}
}

type incompleteSource struct {
	ref string
}

func (s incompleteSource) Models(context.Context) ([]modelview.Model, error) {
	return []modelview.Model{{
		Ref: s.ref, CacheKey: "demo/1", BundleCached: true, WeightsCached: false,
	}}, nil
}

func (incompleteSource) Storage(context.Context) ([]host.Area, error) { return nil, nil }

func TestPreloadDedupesAndBecomesPreloaded(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	h := s.Handler()
	refStr := "flashcli-bundle/demo:1.0.0"

	rec, body := call(t, h, http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("preload = %d: %s", rec.Code, rec.Body.String())
	}
	jobID, _ := body["job_id"].(string)
	if jobID == "" || body["preload"] != preloadLoading {
		t.Fatalf("preload body = %v", body)
	}
	<-p.started

	// A concurrent preload for the same ref shares the running job.
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted || body["job_id"] != jobID {
		t.Fatalf("second preload = %d: %v", rec.Code, body)
	}
	if p.callCount() != 1 {
		t.Fatalf("puller calls = %d, want 1", p.callCount())
	}

	close(p.release)
	if state := waitJobState(t, s.Jobs, jobID); state != "done" {
		t.Fatalf("job state = %s", state)
	}

	// Idempotent: a completed preload returns its state without a new job.
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusOK || body["preload"] != preloadReady {
		t.Fatalf("third preload = %d: %v", rec.Code, body)
	}
	if p.callCount() != 1 {
		t.Fatalf("puller calls = %d, want 1", p.callCount())
	}

	rec, body = call(t, h, http.MethodGet, "/api/v1/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("models = %d", rec.Code)
	}
	model := findModel(t, body, refStr)
	if model == nil || model["preload"] != preloadReady || model["resident"] != "stopped" {
		t.Fatalf("model view = %v", model)
	}

	rec, body = call(t, h, http.MethodGet, "/v1/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("gateway models = %d", rec.Code)
	}
	data, _ := body["data"].([]any)
	found := false
	for _, raw := range data {
		if entry, ok := raw.(map[string]any); ok && entry["id"] == refStr {
			found = true
		}
	}
	if !found {
		t.Fatalf("gateway list does not contain preloaded ref: %v", body)
	}
}

func TestPreloadFailureReturnsToAbsent(t *testing.T) {
	p := &blockingPuller{err: errors.New("network down")}
	s := newPreloadServer(t, p)
	h := s.Handler()
	refStr := "flashcli-bundle/broken:1.0.0"

	rec, body := call(t, h, http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("preload = %d: %s", rec.Code, rec.Body.String())
	}
	jobID, _ := body["job_id"].(string)
	if state := waitJobState(t, s.Jobs, jobID); state != "failed" {
		t.Fatalf("job state = %s", state)
	}
	if got := s.preloads().state(refStr); got != preloadAbsent {
		t.Fatalf("preload state = %s", got)
	}
	rec, body = call(t, h, http.MethodGet, "/api/v1/models", "")
	if rec.Code != http.StatusOK || findModel(t, body, refStr) != nil {
		t.Fatalf("failed ref should not be listed: %v", body)
	}
}

func TestPreloadJobCancelClearsIntent(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	h := s.Handler()
	refStr := "flashcli-bundle/cancel-me:1.0.0"

	rec, body := call(t, h, http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("preload = %d: %s", rec.Code, rec.Body.String())
	}
	jobID, _ := body["job_id"].(string)
	if jobID == "" {
		t.Fatalf("preload body = %v", body)
	}
	<-p.started

	rec, body = call(t, h, http.MethodPost, "/api/v1/jobs/"+jobID+"/cancel", "")
	if rec.Code != http.StatusOK || body["state"] != "canceling" {
		t.Fatalf("cancel = %d: %v", rec.Code, body)
	}
	if state := waitJobState(t, s.Jobs, jobID); state != "canceled" {
		t.Fatalf("cancelled preload state = %s, want canceled", state)
	}
	if got := s.preloads().state(refStr); got != preloadAbsent {
		t.Fatalf("preload state after cancel = %q, want %q", got, preloadAbsent)
	}

	// A cancelled preload leaves no reservation: it can be retried.
	s.Puller = fakePuller{}
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("retry preload = %d: %s", rec.Code, rec.Body.String())
	}
	retryID, _ := body["job_id"].(string)
	if state := waitJobState(t, s.Jobs, retryID); state != "done" {
		t.Fatalf("retry state = %s", state)
	}
	if got := s.preloads().state(refStr); got != preloadReady {
		t.Fatalf("preload state after retry = %q, want %q", got, preloadReady)
	}
}

func TestUnloadBusyWaitsOrForces(t *testing.T) {
	s := newFlowServer(t, &staticLauncher{endpoint: "http://127.0.0.1:1"})
	h := s.Handler()
	if _, err := s.Manager.LoadFor(context.Background(), "xym/demo:1.0.0", "test"); err != nil {
		t.Fatal(err)
	}

	rec, body := call(t, h, http.MethodPost, "/api/v1/models/unload", `{"model":"xym/demo:1.0.0"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("unload busy = %d: %s", rec.Code, rec.Body.String())
	}
	errBody, _ := body["error"].(map[string]any)
	if errBody["code"] != "model_busy" {
		t.Fatalf("error = %v", body)
	}
	if errBody["model"] != "xym/demo:1.0.0" {
		t.Fatalf("busy error must name the model id: %v", body)
	}

	// Stop the resident while unload waits.
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = s.Manager.Unload(context.Background(), "xym/demo:1.0.0")
	}()
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/unload", `{"model":"xym/demo:1.0.0","wait_seconds":2}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unload wait = %d: %s", rec.Code, rec.Body.String())
	}
	if body["preload"] != preloadAbsent || body["removed"] != false {
		t.Fatalf("unload body = %v", body)
	}

	// A busy model with force stops first, then deletes.
	if _, err := s.Manager.LoadFor(context.Background(), "xym/demo:1.0.0", "test"); err != nil {
		t.Fatal(err)
	}
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/unload", `{"model":"xym/demo:1.0.0","force":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unload force = %d: %s", rec.Code, rec.Body.String())
	}
	if len(s.Manager.List()) != 0 {
		t.Fatalf("resident still present after force unload")
	}
}

func TestUnloadRemovesCacheAndReportsSharedAssets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	keys := []string{"a/1.0.0", "b/1.0.0"}
	refs := []string{"xym/a:1.0.0", "xym/b:1.0.0"}
	roots := make([]string, len(keys))
	for i, key := range keys {
		roots[i] = filepath.Join(paths.Bundles(), filepath.FromSlash(key))
		if err := os.MkdirAll(roots[i], 0o755); err != nil {
			t.Fatal(err)
		}
		marker, _ := json.Marshal(map[string]any{
			"ref": refs[i], "cache_key": key, "bundle_root": roots[i],
			"weights_key": "shared/weights", "runtime_id": "shared-runtime",
		})
		if err := os.WriteFile(filepath.Join(roots[i], flashhub.MarkerName), marker, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	weightsDir := filepath.Join(paths.Models(), "shared", "weights")
	if err := os.MkdirAll(weightsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(weightsDir, "weights.bin"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runtime.WriteMarker("shared-runtime", map[string]any{
		"runtime_id": "shared-runtime", "bundle_root": roots[0],
	}); err != nil {
		t.Fatal(err)
	}
	runtimeDir := runtime.Dir("shared-runtime")
	if err := os.WriteFile(filepath.Join(runtimeDir, "torch.bin"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := &Server{Preload: newPreloadStore(filepath.Join(t.TempDir(), "preload.json")), Catalog: identityCatalog{}}
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/unload", `{"model":"xym/a:1.0.0"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unload = %d: %s", rec.Code, rec.Body.String())
	}
	if body["removed"] != true || body["shared_weights"] != true || body["shared_runtime"] != true {
		t.Fatalf("unload body = %v", body)
	}
	if _, err := os.Stat(roots[0]); !os.IsNotExist(err) {
		t.Fatalf("target bundle still exists: %v", err)
	}
	if _, err := os.Stat(roots[1]); err != nil {
		t.Fatalf("other bundle removed: %v", err)
	}
	if _, err := os.Stat(weightsDir); err != nil {
		t.Fatalf("shared weights removed: %v", err)
	}
	if _, err := os.Stat(runtimeDir); err != nil {
		t.Fatalf("shared runtime removed: %v", err)
	}
}

func TestPreloadStatePersistsAcrossStoreReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preload.json")
	first := newPreloadStore(path)
	first.setState("flashcli-bundle/demo:1.0.0", preloadReady, "")
	second := newPreloadStore(path)
	if got := second.state("flashcli-bundle/demo:1.0.0"); got != preloadReady {
		t.Fatalf("state after reload = %s", got)
	}
	second.setState("flashcli-bundle/demo:1.0.0", preloadAbsent, "")
	third := newPreloadStore(path)
	if got := third.state("flashcli-bundle/demo:1.0.0"); got != preloadAbsent {
		t.Fatalf("state after removal = %s", got)
	}
}

func TestReconcilePreloadsDropsStaleIntent(t *testing.T) {
	s := newPreloadServer(t, &blockingPuller{})
	s.Preload.setState("xym/demo:1.0.0", preloadReady, "")
	s.Preload.setState("flashcli-bundle/other:1.0.0", preloadLoading, "preload-1")
	s.reconcilePreloads(context.Background())
	if got := s.Preload.state("xym/demo:1.0.0"); got != preloadAbsent {
		t.Fatalf("stale preloaded state = %s", got)
	}
	if got := s.Preload.state("flashcli-bundle/other:1.0.0"); got != preloadAbsent {
		t.Fatalf("in-flight state = %s", got)
	}
}

func TestPreloadRejectsInsufficientTotalVRAM(t *testing.T) {
	s := newPreloadServer(t, &blockingPuller{})
	s.GPU = func(context.Context) ([]gpu.Device, error) {
		return []gpu.Device{{Index: 0, MemoryTotal: 8 << 30}}, nil
	}
	s.Inspect = func(string) (BundleInfo, error) {
		return BundleInfo{MinVRAMMiB: 12288, GPUCount: 1}, nil
	}
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/preload",
		`{"model":"flashcli-bundle/demo:1.0.0"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("preload = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(body["error"].(string), "12288 MiB") {
		t.Fatalf("error = %v", body)
	}
}

func TestPreloadAcceptsAMDUnifiedMemory(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	s.GPU = func(context.Context) ([]gpu.Device, error) {
		return []gpu.Device{{
			Index: 0, Vendor: "amd", Kind: "rocm", Accel: "gfx1151", UnifiedMemory: true,
			MemoryTotal: 122 << 30, MemoryFree: 120 << 30,
		}}, nil
	}
	s.Inspect = func(string) (BundleInfo, error) {
		return BundleInfo{MinVRAMMiB: 24576, GPUCount: 1}, nil
	}
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/preload",
		`{"model":"flashcli-bundle/demo:1.0.0"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("amd preload = %d: %s", rec.Code, rec.Body.String())
	}
	if body["preload"] != "preloading" {
		t.Fatalf("amd preload body = %v", body)
	}
	<-p.started
	close(p.release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.Preload.state("flashcli-bundle/demo:1.0.0") == preloadReady {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("preload did not finish: %s", s.Preload.state("flashcli-bundle/demo:1.0.0"))
}

func TestPreloadAcceptsNVIDIAUnifiedMemory(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	s.GPU = func(context.Context) ([]gpu.Device, error) {
		return []gpu.Device{{
			Index: 0, Name: "NVIDIA GB10", Vendor: "nvidia", Kind: "cuda",
			Accel: "121", ComputeCap: "12.1", UnifiedMemory: true,
			MemoryTotal: 128 << 30, MemoryFree: 90 << 30,
		}}, nil
	}
	s.Inspect = func(string) (BundleInfo, error) {
		return BundleInfo{MinVRAMMiB: 65536, GPUCount: 1}, nil
	}
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/preload",
		`{"model":"flashcli-bundle/demo:1.0.0"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("unified preload = %d: %s", rec.Code, rec.Body.String())
	}
	if body["preload"] != "preloading" {
		t.Fatalf("unified preload body = %v", body)
	}
	<-p.started
	close(p.release)
	waitUntil(t, 2*time.Second, "preload ready", func() bool {
		return s.Preload.state("flashcli-bundle/demo:1.0.0") == preloadReady
	})
}

func TestPreloadAcceptsCPUPlacementWithoutVisibleGPU(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	s.GPU = func(context.Context) ([]gpu.Device, error) {
		return nil, errors.New("nvidia-smi: executable file not found in $PATH")
	}
	m := placementManifest(t, []string{"cpu-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 27648})
	s.Inspect = func(string) (BundleInfo, error) {
		return BundleInfo{MinVRAMMiB: 27648, GPUCount: 1, Manifest: m}, nil
	}
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/preload",
		`{"model":"flashcli-bundle/demo:1.0.0"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("cpu preload = %d: %s", rec.Code, rec.Body.String())
	}
	if body["preload"] != "preloading" {
		t.Fatalf("cpu preload body = %v", body)
	}
	<-p.started
	close(p.release)
	waitUntil(t, 2*time.Second, "preload ready", func() bool {
		return s.Preload.state("flashcli-bundle/demo:1.0.0") == preloadReady
	})
}

func TestPreloadRejectsVRAMWithoutCPUCell(t *testing.T) {
	s := newPreloadServer(t, &blockingPuller{})
	s.GPU = func(context.Context) ([]gpu.Device, error) {
		return nil, errors.New("nvidia-smi: executable file not found in $PATH")
	}
	m := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 12288})
	s.Inspect = func(string) (BundleInfo, error) {
		return BundleInfo{MinVRAMMiB: 12288, GPUCount: 1, Manifest: m}, nil
	}
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/preload",
		`{"model":"flashcli-bundle/demo:1.0.0"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("preload without CPU cell = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(body["error"].(string), "12288 MiB") {
		t.Fatalf("error = %v", body)
	}
}

func TestUnloadForgetsAliases(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	key := "a/1.0.0"
	root := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref": "xym/a:1.0.0", "cache_key": key, "bundle_root": root,
		"model_name": "ns/a", "model_version": "1.0.0", "model_id": "ns/a:1.0.0",
		"model_ids": []string{"ns/a", "ns/a:1.0.0"},
	})
	if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}

	s := &Server{
		Preload:  newPreloadStore(filepath.Join(t.TempDir(), "preload.json")),
		Catalog:  identityCatalog{},
		DeviceID: "flc_test_device",
		LogDir:   t.TempDir(),
	}
	cache := modelref.OpenCache(modelref.DefaultCachePath(), "flc_test_device")
	cache.Put("ns/a", "", modelref.CacheEntry{Ref: "xym/a:1.0.0"})
	cache.Put("ns/a:1.0.0", "", modelref.CacheEntry{Ref: "xym/a:1.0.0"})

	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/unload", `{"model":"ns/a:1.0.0"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unload = %d: %s", rec.Code, rec.Body.String())
	}
	if body["removed"] != true {
		t.Fatalf("unload body = %v", body)
	}
	if _, ok := cache.Get("ns/a", ""); ok {
		t.Fatal("versionless alias survived unload")
	}
	if _, ok := cache.Get("ns/a:1.0.0", ""); ok {
		t.Fatal("versioned alias survived unload")
	}
}

func TestUnloadIsLocalFirstWithoutCatalog(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	key := "a/1.0.0"
	root := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref": "xym/a:1.0.0", "cache_key": key, "bundle_root": root,
		"model_name": "ns/a", "model_version": "1.0.0", "model_id": "ns/a:1.0.0",
		"model_ids": []string{"ns/a", "ns/a:1.0.0"},
	})
	if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}

	// No Catalog: unload must never need FlashHub.
	s := &Server{
		Preload:  newPreloadStore(filepath.Join(t.TempDir(), "preload.json")),
		DeviceID: "flc_test_device",
		LogDir:   t.TempDir(),
	}
	cache := modelref.OpenCache(modelref.DefaultCachePath(), "flc_test_device")
	cache.Put("ns/a", "", modelref.CacheEntry{Ref: "xym/a:1.0.0"})

	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/unload", `{"model":"ns/a:1.0.0"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unload = %d: %s", rec.Code, rec.Body.String())
	}
	if body["removed"] != true {
		t.Fatalf("unload body = %v", body)
	}
	if _, ok := cache.Get("ns/a", ""); ok {
		t.Fatal("versionless alias survived unload")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("bundle dir still exists: %v", err)
	}
}

func TestUnloadVersionlessUsesCurrentAlias(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	keys := []string{"a/1.0.0", "a/1.0.2"}
	refs := []string{"xym/a:1.0.0", "xym/a:1.0.2"}
	for i, key := range keys {
		root := filepath.Join(paths.Bundles(), filepath.FromSlash(key))
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		marker, _ := json.Marshal(map[string]any{
			"ref": refs[i], "cache_key": key, "bundle_root": root,
			"model_name": "ns/a", "model_version": strings.TrimPrefix(key, "a/"),
			"model_id": "ns/a:" + strings.TrimPrefix(key, "a/"),
		})
		if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), marker, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cache := modelref.OpenCache(modelref.DefaultCachePath(), "flc_test_device")
	// The versionless cursor points at 1.0.0; unload must follow it, not the
	// newest cached version.
	cache.Put("ns/a", "", modelref.CacheEntry{
		Requested: "ns/a", ModelName: "ns/a", Version: "1.0.0", Ref: "xym/a:1.0.0",
	})

	s := &Server{
		Preload:  newPreloadStore(filepath.Join(t.TempDir(), "preload.json")),
		DeviceID: "flc_test_device",
		LogDir:   t.TempDir(),
	}
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/unload", `{"model":"ns/a"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unload = %d: %s", rec.Code, rec.Body.String())
	}
	if body["removed"] != true {
		t.Fatalf("unload body = %v", body)
	}
	if _, err := os.Stat(filepath.Join(paths.Bundles(), filepath.FromSlash("a/1.0.0"))); !os.IsNotExist(err) {
		t.Fatalf("aliased version still cached: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Bundles(), filepath.FromSlash("a/1.0.2"))); err != nil {
		t.Fatalf("newer version should be kept: %v", err)
	}
}

func TestPrepareAppModelSharesPreloadState(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	svc := &apps.Service{Out: io.Discard}
	refStr := "xym/a:1.0.0"
	errCh := make(chan error, 1)
	go func() {
		errCh <- s.prepareAppModel(context.Background(), svc, "ns/a", refStr)
	}()
	<-p.started
	if got := s.preloads().state(refStr); got != preloadLoading {
		t.Fatalf("preload state during app prepare = %q", got)
	}
	views := s.modelViews(context.Background(), nil)
	if len(views) != 1 || views[0].Preload != preloadLoading || views[0].Model.ModelID != "ns/a:1.0.0" {
		t.Fatalf("model view during app prepare = %+v", views)
	}
	close(p.release)
	if err := <-errCh; err != nil {
		t.Fatalf("prepareAppModel = %v", err)
	}
	if got := s.preloads().state(refStr); got != preloadReady {
		t.Fatalf("preload state after app prepare = %q", got)
	}
}

func TestPrepareAppModelClearsStateOnFailure(t *testing.T) {
	p := &blockingPuller{
		started: make(chan struct{}), release: make(chan struct{}),
		err: errors.New("network down"),
	}
	s := newPreloadServer(t, p)
	svc := &apps.Service{Out: io.Discard}
	refStr := "xym/b:1.0.0"
	errCh := make(chan error, 1)
	go func() {
		errCh <- s.prepareAppModel(context.Background(), svc, "ns/b", refStr)
	}()
	<-p.started
	close(p.release)
	if err := <-errCh; err == nil || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("prepareAppModel error = %v", err)
	}
	if got := s.preloads().state(refStr); got != preloadAbsent {
		t.Fatalf("preload state after failed app prepare = %q", got)
	}
}

func TestUnloadWhilePreloadingRequiresForce(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	refStr := "flashcli-bundle/preloading:1.0.0"

	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("preload = %d: %s", rec.Code, rec.Body.String())
	}
	jobID := body["job_id"].(string)
	<-p.started

	rec, body = call(t, s.Handler(), http.MethodPost, "/api/v1/models/unload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusConflict || body["error"].(map[string]any)["code"] != "model_busy" {
		t.Fatalf("unload while preloading = %d: %v", rec.Code, body)
	}
	if state := s.preloads().state(refStr); state != preloadLoading {
		t.Fatalf("preload state changed to %q", state)
	}

	rec, body = call(t, s.Handler(), http.MethodPost, "/api/v1/models/unload",
		`{"model":"`+refStr+`","force":true}`)
	if rec.Code != http.StatusOK || body["preload"] != preloadAbsent {
		t.Fatalf("force unload = %d: %v", rec.Code, body)
	}
	if state := waitJobState(t, s.Jobs, jobID); state != "canceled" {
		t.Fatalf("cancelled preload job state = %s, want canceled", state)
	}
	if state := s.preloads().state(refStr); state != preloadAbsent {
		t.Fatalf("preload state after force unload = %q", state)
	}
}

func TestCleanSkipsPreloadingRef(t *testing.T) {
	p := &blockingPuller{started: make(chan struct{}), release: make(chan struct{})}
	s := newPreloadServer(t, p)
	refStr := "flashcli-bundle/preloading:1.0.0"

	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/preload", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("preload = %d: %s", rec.Code, rec.Body.String())
	}
	<-p.started

	rec, body = call(t, s.Handler(), http.MethodPost, "/api/v1/models/clean", `{"models":["`+refStr+`"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("clean = %d: %s", rec.Code, rec.Body.String())
	}
	results := body["results"].([]any)
	if len(results) != 1 || results[0].(map[string]any)["skipped"] != "preloading" {
		t.Fatalf("clean results = %v", results)
	}
	close(p.release)
	deadline := time.Now().Add(5 * time.Second)
	for s.preloads().state(refStr) != preloadReady {
		if time.Now().After(deadline) {
			t.Fatalf("preload did not finish; state = %q", s.preloads().state(refStr))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
