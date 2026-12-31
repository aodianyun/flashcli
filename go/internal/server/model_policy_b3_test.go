package server

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/modelview"
)

type policyTestSource struct{ ref string }

func (s policyTestSource) Models(context.Context) ([]modelview.Model, error) {
	return []modelview.Model{{
		ModelID: "xym/demo:1.0.0", ModelName: "xym/demo", ModelVersion: "1.0.0",
		BundleRef: s.ref, Ref: s.ref, CacheKey: "demo/1",
		BundleCached: true, WeightsCached: true,
		Capabilities: []string{"openai.chat"},
	}}, nil
}
func (policyTestSource) Storage(context.Context) ([]host.Area, error) { return nil, nil }

func newPolicyTestServer(t *testing.T, inv func(context.Context) DeviceInventory, m *manifest.Manifest) *Server {
	t.Helper()
	refStr := "xym/demo:1.0.0"
	inspect := func(string) (BundleInfo, error) {
		return BundleInfo{Name: "demo", EngineServe: true, Manifest: m, Capabilities: []string{"openai.chat"}}, nil
	}
	launcher := &lifecycleLauncher{}
	manager := NewManagerWithOptions(launcher, ManagerOptions{Inspect: inspect})
	scheduler := NewScheduler(manager, SchedulerOptions{
		Inspect: inspect, Inventory: inv, IdleStopSeconds: 3600, VRAMHeadroomMiB: 0,
	})
	return &Server{
		HostOS: "linux", HostArch: "amd64",
		Source: policyTestSource{ref: refStr}, Catalog: identityCatalog{}, Puller: fakePuller{},
		Jobs: NewJobManager(), Manager: manager, Scheduler: scheduler,
		Preload: newPreloadStore(filepath.Join(t.TempDir(), "preload.json")),
		Started: time.Now(), Inspect: inspect,
	}
}

func TestModelPolicyPersistsAndWarmReleaseSemantics(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	refStr := "xym/demo:1.0.0"
	m := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 1024})
	inv := func(context.Context) DeviceInventory { return singleGPUInventory(8 << 30) }
	s := newPolicyTestServer(t, inv, m)
	h := s.Handler()

	rec, body := call(t, h, http.MethodPut, "/api/v1/models/policy", `{"model":"`+refStr+`","policy":"resident"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put policy = %d: %s", rec.Code, rec.Body.String())
	}
	if body["policy"] != policyResident || body["policy_persisted"] != true || body["resident_persisted"] != false {
		t.Fatalf("policy body = %s", rec.Body.String())
	}
	if body["state"] != residentStopped || body["preload"] == "" {
		t.Fatalf("policy state = %s", rec.Body.String())
	}
	occ, _ := body["estimated_occupancy"].(map[string]any)
	if occ == nil || occ["declared_min_vram_bytes"] != float64(1024*1024*1024) {
		t.Fatalf("policy occupancy = %s", rec.Body.String())
	}
	if _, ok := body["affected_models"]; !ok {
		t.Fatalf("policy missing affected_models: %s", rec.Body.String())
	}

	// Invalid policy/missing version are rejected.
	if rec, _ := call(t, h, http.MethodPut, "/api/v1/models/policy", `{"model":"xym/demo","policy":"resident"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unversioned policy = %d, want 400", rec.Code)
	}
	if rec, _ := call(t, h, http.MethodPut, "/api/v1/models/policy", `{"model":"`+refStr+`","policy":"always"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid policy = %d, want 400", rec.Code)
	}

	// A second server instance (same home) sees the persisted policy.
	s2 := newPolicyTestServer(t, inv, m)
	rec, body = call(t, s2.Handler(), http.MethodGet, "/api/v1/models/policy?model="+refStr, "")
	if rec.Code != http.StatusOK || body["policy"] != policyResident {
		t.Fatalf("persisted policy = %d: %s", rec.Code, rec.Body.String())
	}

	// Warm starts a job and the model becomes ready resident.
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/warm", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusAccepted || body["job_id"] == "" || body["resident"] != residentStarting {
		t.Fatalf("warm = %d: %s", rec.Code, rec.Body.String())
	}
	jobID := body["job_id"].(string)
	if state := waitJobState(t, s.Jobs, jobID); state != "done" {
		t.Fatalf("warm job state = %s", state)
	}
	if !s.Scheduler.ReadyResident(refStr) {
		t.Fatal("warm did not make the model resident")
	}
	rec, body = call(t, h, http.MethodGet, "/api/v1/models/policy?model="+refStr, "")
	if rec.Code != http.StatusOK || body["state"] != residentReady || body["resident_persisted"] != false {
		t.Fatalf("policy after warm = %d: %s", rec.Code, rec.Body.String())
	}
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/warm", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusOK || body["warmed"] != true || body["resident"] != residentReady {
		t.Fatalf("warm ready = %d: %s", rec.Code, rec.Body.String())
	}

	// An active request lease blocks release with a structured reason.
	lease, _, err := s.Scheduler.AcquireContext(context.Background(), refStr)
	if err != nil {
		t.Fatalf("acquire lease: %v", err)
	}
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/release", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusConflict || body["code"] != "active_requests" || body["active_requests"].(float64) < 1 {
		t.Fatalf("busy release = %d: %s", rec.Code, rec.Body.String())
	}
	lease.Release()

	// Release stops the resident but keeps cached files and the saved policy.
	rec, body = call(t, h, http.MethodPost, "/api/v1/models/release", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusOK || body["released"] != true || body["resident"] != residentStopped || body["files_retained"] != true {
		t.Fatalf("release = %d: %s", rec.Code, rec.Body.String())
	}
	if s.Scheduler.ReadyResident(refStr) {
		t.Fatal("release left the resident running")
	}
	if s.preloads().state(refStr) == preloadAbsent {
		t.Fatal("release dropped the cached/preloaded state")
	}
	if e, ok := s.policies().entry(refStr); !ok || e.Policy != policyResident {
		t.Fatalf("release changed policy: %+v ok=%v", e, ok)
	}
}

func TestWarmReportsResourceShortageWithAffectedModels(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	refStr := "xym/demo:1.0.0"
	m := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 4096})
	// Total GPU memory can fit the model (preload check), but free memory cannot.
	inv := func(context.Context) DeviceInventory { return singleGPUInventory(1 << 30) }
	s := newPolicyTestServer(t, inv, m)
	rec, body := call(t, s.Handler(), http.MethodPost, "/api/v1/models/warm", `{"model":"`+refStr+`"}`)
	if rec.Code != http.StatusConflict || body["code"] != "no_placement" || body["reason"] != reasonResourceExhausted {
		t.Fatalf("warm shortage = %d: %s", rec.Code, rec.Body.String())
	}
	if body["model"] != refStr {
		t.Fatalf("shortage model = %v", body["model"])
	}
	if _, ok := body["affected_models"].([]any); !ok {
		t.Fatalf("shortage affected_models = %s", rec.Body.String())
	}
}
