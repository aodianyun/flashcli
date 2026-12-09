package server

import (
	"context"
	"encoding/json"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// hostArchToken is the runtime-cell arch token this host reports, mirroring the
// preflight GOARCH mapping. Fixtures build cells from it so the same manifests
// describe a runtime the host can select on both amd64 and arm64 hosts.
func hostArchToken() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return runtime.GOARCH
}

// envKeyArchRe matches the arch segment of a runtime environment key.
var envKeyArchRe = regexp.MustCompile(`-linux-(?:x86_64|aarch64|arm64)-py`)

// hostEnvKey rewrites the arch segment of a fixture env key to this host's arch.
func hostEnvKey(key string) string {
	return envKeyArchRe.ReplaceAllString(key, "-linux-"+hostArchToken()+"-py")
}

func placementManifestData(envs []string, resources map[string]any) map[string]any {
	defaults := map[string]any{
		"python_abi": "312",
		"entry": map[string]any{
			"run":   map[string]any{"kind": "python", "module": "run", "attr": "RunEngine"},
			"serve": map[string]any{"kind": "python", "module": "serve", "attr": "ServeEngine"},
		},
	}
	if resources != nil {
		defaults["resources"] = resources
	}
	envMap := map[string]any{}
	for _, key := range envs {
		key = hostEnvKey(key)
		envMap[key] = map[string]any{"runtime": "runtime/" + key}
	}
	return map[string]any{
		"format": manifest.Format, "format_version": 4, "protocol_version": 1,
		"name": "demo", "defaults": defaults, "environments": envMap,
	}
}

func placementManifest(t *testing.T, envs []string, resources map[string]any) *manifest.Manifest {
	t.Helper()
	m, err := manifest.LoadData(placementManifestData(envs, resources), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func twoGPUInventory(freeSecond int64) DeviceInventory {
	return inventoryFrom([]gpu.Device{
		{Index: 0, Name: "RTX 4090", MemoryTotal: 24 << 30, MemoryUsed: 4 << 30, MemoryFree: 20 << 30, ComputeCap: "8.9"},
		{Index: 1, Name: "RTX 5090", MemoryTotal: 32 << 30, MemoryUsed: 32<<30 - freeSecond, MemoryFree: freeSecond, ComputeCap: "12.0"},
	}, "")
}

func TestPlacementSingleAndMultiGPU(t *testing.T) {
	inv := twoGPUInventory(28 << 30)
	m := placementManifest(t, []string{
		"sm89-cu124-linux-x86_64-py312",
		"sm120-cu124-linux-x86_64-py312",
		"cpu-linux-x86_64-py312",
	}, map[string]any{"min_vram_mib": 8192})

	req := placementFor("xym/demo:1.0.0", m, inv, "124", 512)
	if !req.GPUCompatible || len(req.GPUs) != 1 || req.GPUs[0] != "0" {
		t.Fatalf("single GPU placement = %+v", req)
	}
	if req.CPUAdmitted {
		t.Fatalf("CPU should not be admitted while a GPU is available: %+v", req)
	}

	m = placementManifest(t, []string{
		"sm89-cu124-linux-x86_64-py312",
		"sm120-cu124-linux-x86_64-py312",
	}, map[string]any{"min_vram_mib": 8192, "gpu_count": 2})
	req = placementFor("xym/demo:1.0.0", m, inv, "124", 512)
	if !req.GPUCompatible || len(req.GPUs) != 2 || req.GPUs[0] != "0" || req.GPUs[1] != "1" {
		t.Fatalf("multi GPU placement = %+v", req)
	}
}

func TestPlacementAllOrNothingGPUReservation(t *testing.T) {
	// The second GPU has only 4 GiB free: a 2-GPU model cannot be placed, and
	// the scheduler must not fall back to CPU while a GPU runtime exists.
	inv := twoGPUInventory(4 << 30)
	m := placementManifest(t, []string{
		"sm89-cu124-linux-x86_64-py312",
		"sm120-cu124-linux-x86_64-py312",
		"cpu-linux-x86_64-py312",
	}, map[string]any{"min_vram_mib": 8192, "gpu_count": 2})

	req := placementFor("xym/demo:1.0.0", m, inv, "124", 512)
	if !req.GPUCompatible || len(req.GPUs) != 0 {
		t.Fatalf("placement = %+v", req)
	}
	if req.Reason != reasonResourceExhausted {
		t.Fatalf("reason = %q", req.Reason)
	}
	if !req.CPUCompatible || req.CPUAdmitted {
		t.Fatalf("CPU must stay a compatibility fact but not a fallback: %+v", req)
	}
}

func TestPlacementCPUFallbackOnlyWithoutGPURuntime(t *testing.T) {
	inv := twoGPUInventory(28 << 30)
	m := placementManifest(t, []string{"cpu-linux-x86_64-py312"}, nil)
	req := placementFor("xym/demo:1.0.0", m, inv, "124", 512)
	if req.GPUCompatible || !req.CPUCompatible || !req.CPUAdmitted {
		t.Fatalf("CPU-only placement = %+v", req)
	}
	applyCPUPolicy(&req, true)
	if req.CPUAdmitted || req.Reason != reasonNoCompatibleRuntime {
		t.Fatalf("disabled CPU placement = %+v", req)
	}

	m = placementManifest(t, []string{"sm86-cu124-linux-x86_64-py312"}, nil)
	req = placementFor("xym/demo:1.0.0", m, inv, "124", 512)
	if req.GPUCompatible || req.CPUCompatible {
		t.Fatalf("incompatible runtime placement = %+v", req)
	}
	if req.Reason != reasonNoCompatibleRuntime {
		t.Fatalf("reason = %q", req.Reason)
	}
}

func TestPlacementCPURAMAdmission(t *testing.T) {
	inv := inventoryFrom(nil, "")
	m := placementManifest(t, []string{"cpu-linux-x86_64-py312"}, map[string]any{"min_ram_mib": 1 << 20})
	req := placementFor("xym/demo:1.0.0", m, inv, "", 512)
	if !req.CPUCompatible || req.CPUAdmitted {
		t.Fatalf("CPU RAM admission = %+v", req)
	}
	if req.Reason != reasonResourceExhausted {
		t.Fatalf("reason = %q", req.Reason)
	}
}

func TestDevicesEndpoint(t *testing.T) {
	gpus := []gpu.Device{
		{Index: 0, Name: "RTX 4090", MemoryTotal: 24 << 30, MemoryFree: 20 << 30, ComputeCap: "8.9", DriverVersion: "555.1"},
		{Index: 1, Name: "RTX 5090", MemoryTotal: 32 << 30, MemoryFree: 28 << 30, ComputeCap: "12.0", DriverVersion: "555.1"},
	}
	s := &Server{
		GPU:             func(context.Context) ([]gpu.Device, error) { return gpus, nil },
		VRAMHeadroomMiB: 1024,
	}
	rec, body := call(t, s.Handler(), http.MethodGet, "/api/v1/devices", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("devices = %d: %s", rec.Code, rec.Body.String())
	}
	devices, ok := body["devices"].([]any)
	if !ok || len(devices) != 3 {
		t.Fatalf("devices = %v", body["devices"])
	}
	if body["vram_headroom_mib"].(float64) != 1024 {
		t.Fatalf("headroom = %v", body["vram_headroom_mib"])
	}
	first, _ := devices[0].(map[string]any)
	if first["kind"] != "cuda" || first["id"] != "0" || first["compute_cap"] != "8.9" {
		t.Fatalf("first device = %v", first)
	}
	cpu, _ := devices[2].(map[string]any)
	if cpu["kind"] != "cpu" || cpu["id"] != "cpu" {
		t.Fatalf("cpu device = %v", cpu)
	}
}

type serveSource struct{}

func (serveSource) Models(context.Context) ([]modelview.Model, error) {
	return []modelview.Model{{Ref: "xym/demo:1.0.0", CacheKey: "demo/1", Serve: true}}, nil
}
func (serveSource) Storage(context.Context) ([]host.Area, error) { return nil, nil }

func TestSchedulerEndpointReportsPlacement(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	envs := []string{"sm89-cu124-linux-x86_64-py312", "cpu-linux-x86_64-py312"}
	root := filepath.Join(paths.Bundles(), "demo", "1")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	blob, err := json.Marshal(placementManifestData(envs, map[string]any{"min_vram_mib": 8192}))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, flashhub.ManifestPath), blob, 0o644); err != nil {
		t.Fatal(err)
	}

	s := &Server{
		Source: serveSource{},
		GPU: func(context.Context) ([]gpu.Device, error) {
			return []gpu.Device{{Index: 0, Name: "RTX 4090", MemoryTotal: 24 << 30, MemoryFree: 20 << 30, ComputeCap: "8.9"}}, nil
		},
	}
	rec, body := call(t, s.Handler(), http.MethodGet, "/api/v1/scheduler", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("scheduler = %d: %s", rec.Code, rec.Body.String())
	}
	reqs, ok := body["requirements"].([]any)
	if !ok || len(reqs) != 1 {
		t.Fatalf("requirements = %v", body["requirements"])
	}
	req, _ := reqs[0].(map[string]any)
	if req["model"] != "xym/demo:1.0.0" || req["gpu_compatible"] != true {
		t.Fatalf("requirement = %v", req)
	}
}

func TestVRAMHeadroomDefaultAndEnv(t *testing.T) {
	s := &Server{}
	if got := s.vramHeadroomMiB(); got != 512 {
		t.Fatalf("default headroom = %d, want 512", got)
	}
	t.Setenv("FLASHCLI_VRAM_HEADROOM_MIB", "4096")
	if got := s.vramHeadroomMiB(); got != 4096 {
		t.Fatalf("env headroom = %d, want 4096", got)
	}
	t.Setenv("FLASHCLI_VRAM_HEADROOM_MIB", "0")
	if got := s.vramHeadroomMiB(); got != 0 {
		t.Fatalf("explicit env headroom = %d, want 0", got)
	}
	s.VRAMHeadroomMiB = 1024
	if got := s.vramHeadroomMiB(); got != 1024 {
		t.Fatalf("config headroom = %d, want 1024", got)
	}
}

func TestVRAMNeedUsesDeclaredPeakAndLegacyFloor(t *testing.T) {
	cases := []struct {
		name     string
		minVRAM  int64
		headroom int64
		want     int64
	}{
		{"declared plus default headroom", 4096, 512, 4608},
		{"declared explicit zero headroom", 4096, 0, 4096},
		{"legacy gets conservative floor", 0, 512, 6144},
		{"legacy explicit zero disables floor", 0, 0, 0},
		{"legacy larger headroom wins", 0, 8192, 8192},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := vramNeedMiB(tc.minVRAM, tc.headroom); got != tc.want {
				t.Fatalf("vramNeedMiB(%d, %d) = %d, want %d", tc.minVRAM, tc.headroom, got, tc.want)
			}
		})
	}
}

func amdInventory() DeviceInventory {
	inv := inventoryFrom([]gpu.Device{{
		Index: 0, Name: "Radeon 8060S", Vendor: "amd", Kind: "rocm",
		Accel: "gfx1151", UnifiedMemory: true,
		MemoryTotal: 122 << 30, MemoryFree: 120 << 30, MemoryUsed: 2 << 30,
	}}, "")
	inv.Vendor, inv.Accel, inv.RuntimeTag = "amd", "gfx1151", "102"
	return inv
}

func TestInventoryFromAMDUnified(t *testing.T) {
	inv := amdInventory()
	if len(inv.Devices) != 2 {
		t.Fatalf("devices = %d", len(inv.Devices))
	}
	d := inv.Devices[0]
	if d.Kind != "rocm" || d.Vendor != "amd" || d.Accel != "gfx1151" || !d.UnifiedMemory {
		t.Fatalf("amd device = %+v", d)
	}
	if inv.Vendor != "amd" || inv.Accel != "gfx1151" || inv.RuntimeTag != "102" {
		t.Fatalf("inventory = %+v", inv)
	}
}

func TestPlacementAMDAPUUnifiedMemory(t *testing.T) {
	envKey := preflight.HostEnvKeyForAccel("amd", "gfx1151", "102", runtime.GOOS, runtime.GOARCH, "312")
	m := placementManifest(t, []string{envKey}, map[string]any{"min_vram_mib": 24576})
	req := placementFor("AMD/demo:1.0.0", m, amdInventory(), "", 512)
	if !req.GPUCompatible || len(req.GPUs) != 1 || req.GPUs[0] != "0" {
		t.Fatalf("amd placement = %+v", req)
	}
	if req.GPUCells[0] != envKey {
		t.Fatalf("cells = %v", req.GPUCells)
	}
	if req.CPUCompatible || req.CPUAdmitted {
		t.Fatalf("CPU must not be a candidate for an AMD-only bundle: %+v", req)
	}
}

func TestPlacementAMDWrongGFX(t *testing.T) {
	envKey := preflight.HostEnvKeyForAccel("amd", "gfx942", "102", runtime.GOOS, runtime.GOARCH, "312")
	m := placementManifest(t, []string{envKey}, map[string]any{"min_vram_mib": 4096})
	req := placementFor("AMD/demo:1.0.0", m, amdInventory(), "", 512)
	if req.GPUCompatible || req.CPUCompatible {
		t.Fatalf("wrong gfx placement = %+v", req)
	}
	if req.Reason != reasonNoCompatibleRuntime {
		t.Fatalf("reason = %q", req.Reason)
	}
}

func TestDevicesEndpointAMD(t *testing.T) {
	s := &Server{
		GPU: func(context.Context) ([]gpu.Device, error) {
			return []gpu.Device{{
				Index: 0, Name: "Radeon 8060S", Vendor: "amd", Kind: "rocm",
				Accel: "gfx1151", UnifiedMemory: true,
				MemoryTotal: 122 << 30, MemoryFree: 120 << 30,
			}}, nil
		},
	}
	rec, body := call(t, s.Handler(), http.MethodGet, "/api/v1/devices", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("devices = %d: %s", rec.Code, rec.Body.String())
	}
	devices := body["devices"].([]any)
	first := devices[0].(map[string]any)
	if first["kind"] != "rocm" || first["vendor"] != "amd" || first["accel"] != "gfx1151" || first["unified_memory"] != true {
		t.Fatalf("amd device payload = %v", first)
	}
}

func TestPlanLockedUsesAMDVisibilityEnv(t *testing.T) {
	envKey := preflight.HostEnvKeyForAccel("amd", "gfx1151", "102", runtime.GOOS, runtime.GOARCH, "312")
	m := placementManifest(t, []string{envKey}, map[string]any{"min_vram_mib": 24576})
	s := &Scheduler{opts: SchedulerOptions{VRAMHeadroomMiB: 512}}
	plan, err := s.planLocked("AMD/demo:1.0.0", BundleInfo{Manifest: m}, amdInventory())
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Devices) != 1 || plan.Devices[0] != "0" {
		t.Fatalf("amd devices = %v", plan.Devices)
	}
	if len(plan.Env) != 2 || plan.Env[0] != "HIP_VISIBLE_DEVICES=0" || plan.Env[1] != "ROCR_VISIBLE_DEVICES=0" {
		t.Fatalf("amd visibility = %v", plan.Env)
	}
}

func TestPlacementFitsDeclaredModelOnEightGBCard(t *testing.T) {
	inv := inventoryFrom([]gpu.Device{{
		Index: 0, Name: "RTX 4060", MemoryTotal: 8188 << 20, MemoryFree: 6 << 30,
		ComputeCap: "8.9",
	}}, "")
	m := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, map[string]any{"min_vram_mib": 4096})
	req := placementFor("xym/demo:1.0.0", m, inv, inv.CUDATag, 512)
	if len(req.GPUs) != 1 || req.GPUs[0] != "0" {
		t.Fatalf("8 GiB placement = %+v", req)
	}

	// A legacy bundle without min_vram_mib still uses the conservative floor.
	legacy := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, nil)
	req = placementFor("xym/demo:1.0.0", legacy, inv, inv.CUDATag, 512)
	if len(req.GPUs) != 1 {
		t.Fatalf("legacy 6 GiB placement = %+v", req)
	}
}
