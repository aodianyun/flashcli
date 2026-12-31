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

type accessTestSource struct {
	rows []modelview.Model
}

func (s accessTestSource) Models(context.Context) ([]modelview.Model, error) {
	return append([]modelview.Model(nil), s.rows...), nil
}
func (s accessTestSource) Storage(context.Context) ([]host.Area, error) { return nil, nil }

func accessTestManifest(t *testing.T, envs []string, resources map[string]any, access, adaptation map[string]any) *manifest.Manifest {
	t.Helper()
	data := placementManifestData(envs, resources)
	if access != nil {
		data["access"] = access
	}
	if adaptation != nil {
		data["adaptation"] = adaptation
	}
	m, err := manifest.LoadData(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func modelRow(id string, bundleBytes, weightsBytes, runtimeBytes int64, runtimeID string, caps ...string) modelview.Model {
	return modelview.Model{
		ModelID: id, ModelName: id[:len(id)-len(":1.0.0")], ModelVersion: "1.0.0",
		BundleRef: id, Ref: id, CacheKey: "test/" + id,
		BundleCached: true, WeightsCached: true, Serve: true,
		Capabilities: caps, RuntimeID: runtimeID,
		BundleBytes: bundleBytes, WeightsBytes: weightsBytes, RuntimeBytes: runtimeBytes,
	}
}

func newAccessTestServer(t *testing.T, rows []modelview.Model, manifests map[string]*manifest.Manifest, inv DeviceInventory) *Server {
	t.Helper()
	inspect := func(refStr string) (BundleInfo, error) {
		m, ok := manifests[refStr]
		if !ok {
			return BundleInfo{}, context.Canceled
		}
		caps := []string{"openai.chat"}
		for _, row := range rows {
			if row.Ref == refStr && len(row.Capabilities) > 0 {
				caps = row.Capabilities
			}
		}
		return BundleInfo{Name: refStr, EngineServe: true, Manifest: m, Capabilities: caps}, nil
	}
	manager := NewManagerWithOptions(&lifecycleLauncher{}, ManagerOptions{Inspect: inspect})
	scheduler := NewScheduler(manager, SchedulerOptions{
		Inspect:         inspect,
		Inventory:       func(context.Context) DeviceInventory { return inv },
		IdleStopSeconds: 3600,
	})
	return &Server{
		HostOS: "linux", HostArch: "amd64",
		Source: accessTestSource{rows: rows}, Catalog: identityCatalog{}, Puller: fakePuller{},
		Jobs: NewJobManager(), Manager: manager, Scheduler: scheduler,
		Preload: newPreloadStore(filepath.Join(t.TempDir(), "preload.json")),
		Started: time.Now(), Inspect: inspect,
	}
}

func findModelEntry(t *testing.T, body map[string]any, key, id string) map[string]any {
	t.Helper()
	items, _ := body[key].([]any)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item == nil {
			continue
		}
		if item["model"] == id || item["id"] == id {
			return item
		}
	}
	t.Fatalf("model %s missing from %s: %v", id, key, body)
	return nil
}

func TestModelAccessAdaptationAndAvailabilityMetadata(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	sm89 := []string{"sm89-cu124-linux-x86_64-py312"}
	rows := []modelview.Model{
		modelRow("acme/restricted:1.0.0", 0, 0, 0, "", "openai.chat"),
		modelRow("acme/open:1.0.0", 100, 200, 300, "py312-cpu-x86_64", "openai.chat"),
		modelRow("acme/open:2.0.0", 0, 0, 0, "", "openai.chat", "openai.embeddings"),
		modelRow("acme/incompatible:1.0.0", 0, 0, 0, "", "openai.chat"),
		modelRow("acme/insufficient:1.0.0", 0, 0, 0, "", "openai.chat"),
	}
	// Row builder above uses the same version prefix; rewrite the same-name
	// second version explicitly.
	rows[2].ModelID = "acme/open:2.0.0"
	rows[2].Ref = "acme/open:2.0.0"
	rows[2].BundleRef = "acme/open:2.0.0"
	rows[2].ModelVersion = "2.0.0"

	manifests := map[string]*manifest.Manifest{
		"acme/restricted:1.0.0": accessTestManifest(t, sm89, map[string]any{"min_vram_mib": 1024},
			map[string]any{
				"source_type": "vendor", "scope": "vendor_only",
				"allowed_methods": []any{"openai.chat"}, "restriction_reason": "vendor_license_only",
			},
			map[string]any{
				"min_version": "9.9.9", "download_bytes": 123456, "temp_space_bytes": 234567,
				"startup_peak_vram_bytes": 345678, "startup_peak_ram_bytes": 456789,
			}),
		"acme/open:1.0.0": accessTestManifest(t, sm89, map[string]any{"min_vram_mib": 1024}, nil, nil),
		"acme/open:2.0.0": accessTestManifest(t, sm89, map[string]any{"min_vram_mib": 1024},
			map[string]any{"source_type": "third_party", "scope": "third_party", "allowed_methods": []any{"openai.embeddings"}}, nil),
		"acme/incompatible:1.0.0": accessTestManifest(t, []string{"sm120-cu124-linux-x86_64-py312"},
			map[string]any{"min_vram_mib": 1024}, nil, nil),
		"acme/insufficient:1.0.0": accessTestManifest(t, sm89, map[string]any{"min_vram_mib": 4096}, nil, nil),
	}
	inv := singleGPUInventory(8 << 30)
	s := newAccessTestServer(t, rows, manifests, inv)
	// A preload-only ghost row has unknown local metadata.
	s.preloads().setState("acme/ghost:1.0.0", preloadLoading, "job-ghost")
	h := s.Handler()

	rec, body := call(t, h, http.MethodGet, "/api/v1/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("models = %d: %s", rec.Code, rec.Body.String())
	}
	restricted := findModelEntry(t, body, "models", "acme/restricted:1.0.0")
	access, _ := restricted["access"].(map[string]any)
	if access == nil || access["source_type"] != "vendor" || access["scope"] != accessScopeVendorOnly ||
		access["restriction_reason"] != "vendor_license_only" {
		t.Fatalf("restricted access = %v", restricted["access"])
	}
	methods, _ := access["allowed_methods"].([]any)
	if len(methods) != 1 || methods[0] != "openai.chat" {
		t.Fatalf("restricted methods = %v", access["allowed_methods"])
	}
	adapt, _ := restricted["adaptation"].(map[string]any)
	sources, _ := adapt["sources"].(map[string]any)
	if adapt["min_version"] != "9.9.9" || adapt["download_bytes"] != float64(123456) ||
		adapt["temp_space_bytes"] != float64(234567) || adapt["startup_peak_vram_bytes"] != float64(345678) ||
		adapt["startup_peak_ram_bytes"] != float64(456789) {
		t.Fatalf("restricted adaptation = %v", adapt)
	}
	if sources["min_version"] != measurementDeclared || sources["download_bytes"] != measurementDeclared ||
		sources["temp_space_bytes"] != measurementDeclared || sources["startup_peak_vram_bytes"] != measurementDeclared ||
		sources["runtime"] != measurementDeclared {
		t.Fatalf("restricted adaptation sources = %v", sources)
	}
	avail, _ := restricted["availability"].(map[string]any)
	if avail == nil || avail["state"] != availabilityCompatible {
		t.Fatalf("restricted availability = %v", restricted["availability"])
	}

	// Measured cache sizes and estimated temp space are distinguished.
	open1 := findModelEntry(t, body, "models", "acme/open:1.0.0")
	openAccess := open1["access"].(map[string]any)
	if openAccess["source_type"] != "third_party" || openAccess["scope"] != accessScopeThirdParty {
		t.Fatalf("open access = %v", openAccess)
	}
	openAdapt := open1["adaptation"].(map[string]any)
	openSources := openAdapt["sources"].(map[string]any)
	if openAdapt["runtime"] != "py312-cpu-x86_64" || openAdapt["download_bytes"] != float64(600) ||
		openAdapt["temp_space_bytes"] != float64(600) {
		t.Fatalf("open adaptation = %v", openAdapt)
	}
	if openSources["runtime"] != measurementMeasured || openSources["download_bytes"] != measurementMeasured ||
		openSources["temp_space_bytes"] != measurementEstimated {
		t.Fatalf("open adaptation sources = %v", openSources)
	}

	// Same model name, different versions keep their own access/adaptation.
	open2 := findModelEntry(t, body, "models", "acme/open:2.0.0")
	open2Access := open2["access"].(map[string]any)
	if open2Access["scope"] != accessScopeThirdParty {
		t.Fatalf("open2 access = %v", open2Access)
	}
	methods2, _ := open2Access["allowed_methods"].([]any)
	if len(methods2) != 1 || methods2[0] != "openai.embeddings" {
		t.Fatalf("open2 methods = %v", open2Access["allowed_methods"])
	}

	incompat := findModelEntry(t, body, "models", "acme/incompatible:1.0.0")
	incAvail := incompat["availability"].(map[string]any)
	if incAvail["state"] != availabilityIncompatible || incAvail["reason"] != reasonNoCompatibleRuntime {
		t.Fatalf("incompatible availability = %v", incAvail)
	}
	// Resource shortage is temporary: the same metadata becomes compatible when
	// free memory is sufficient and resource_unavailable when it is not.
	insuffAvail := findModelEntry(t, body, "models", "acme/insufficient:1.0.0")["availability"].(map[string]any)
	if insuffAvail["state"] != availabilityCompatible {
		t.Fatalf("sufficient resource availability = %v", insuffAvail)
	}
	tight := newAccessTestServer(t, rows, manifests, singleGPUInventory(1<<30))
	rec, tightBody := call(t, tight.Handler(), http.MethodGet, "/api/v1/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("tight models = %d: %s", rec.Code, rec.Body.String())
	}
	resAvail := findModelEntry(t, tightBody, "models", "acme/insufficient:1.0.0")["availability"].(map[string]any)
	if resAvail["state"] != availabilityResourceUnavail || resAvail["reason"] != reasonResourceExhausted {
		t.Fatalf("resource availability = %v", resAvail)
	}
	ghost := findModelEntry(t, body, "models", "acme/ghost:1.0.0")
	ghostAvail := ghost["availability"].(map[string]any)
	if ghostAvail["state"] != availabilityUnknown {
		t.Fatalf("unknown availability = %v", ghostAvail)
	}

	// Gateway /v1/models carries the same metadata and rejects vendor-only models.
	rec, gwBody := call(t, h, http.MethodGet, "/v1/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("gateway models = %d: %s", rec.Code, rec.Body.String())
	}
	gwRestricted := findModelEntry(t, gwBody, "data", "acme/restricted:1.0.0")
	if gwRestricted["access"].(map[string]any)["scope"] != accessScopeVendorOnly {
		t.Fatalf("gateway access = %v", gwRestricted)
	}
	if _, ok := gwRestricted["adaptation"].(map[string]any); !ok {
		t.Fatalf("gateway adaptation missing: %v", gwRestricted)
	}
	if _, ok := gwRestricted["availability"].(map[string]any); !ok {
		t.Fatalf("gateway availability missing: %v", gwRestricted)
	}

	// Calling a vendor-only model is rejected even when the exact id is known.
	rec, errBody := call(t, h, http.MethodPost, "/v1/chat/completions",
		`{"model":"acme/restricted:1.0.0","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted call = %d: %s", rec.Code, rec.Body.String())
	}
	errObj, _ := errBody["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "model_restricted" || errObj["type"] != "permission_error" {
		t.Fatalf("restricted error = %s", rec.Body.String())
	}
}

func TestModelAccessRestrictedMethodAndVersionedLookup(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	sm89 := []string{"sm89-cu124-linux-x86_64-py312"}
	rows := []modelview.Model{
		modelRow("acme/methods:1.0.0", 0, 0, 0, "", "openai.chat", "openai.embeddings"),
	}
	manifests := map[string]*manifest.Manifest{
		"acme/methods:1.0.0": accessTestManifest(t, sm89, map[string]any{"min_vram_mib": 1024},
			map[string]any{"source_type": "third_party", "scope": "third_party", "allowed_methods": []any{"openai.chat"}}, nil),
	}
	s := newAccessTestServer(t, rows, manifests, singleGPUInventory(8<<30))
	h := s.Handler()

	// Capability exists but is not in allowed_methods.
	rec, body := call(t, h, http.MethodPost, "/v1/embeddings",
		`{"model":"acme/methods:1.0.0","input":"hello"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted method = %d: %s", rec.Code, rec.Body.String())
	}
	errObj, _ := body["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "method_restricted" {
		t.Fatalf("restricted method error = %s", rec.Body.String())
	}

	// Versioned model lookup resolves the matching version metadata.
	rec, body = call(t, h, http.MethodGet, "/api/v1/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("models = %d: %s", rec.Code, rec.Body.String())
	}
	row := findModelEntry(t, body, "models", "acme/methods:1.0.0")
	if row["availability"].(map[string]any)["state"] != availabilityCompatible {
		t.Fatalf("versioned availability = %v", row["availability"])
	}
}
