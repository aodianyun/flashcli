package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

func intelInventory(free int64) DeviceInventory {
	inv := inventoryFromFor([]gpu.Device{{
		Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
		Accel: "xelp", RuntimeTag: "ze", FormFactor: "integrated", UnifiedMemory: true,
		Runtimes:    []gpu.RuntimeCapability{{Name: "ze"}},
		MemoryTotal: 8 << 30, MemoryUsed: (8 << 30) - free, MemoryFree: free,
		DriverVersion: "32.0.101.7088",
	}}, "", "windows", "amd64")
	inv.Vendor, inv.Accel, inv.RuntimeTag = "intel", "xelp", "ze"
	inv.Runtimes = []gpu.RuntimeCapability{{Name: "ze"}}
	return inv
}

func intelPlacementManifest(t *testing.T, envKey string, match map[string]any, resources map[string]any) *manifest.Manifest {
	t.Helper()
	data := placementManifestData([]string{}, resources)
	if match != nil {
		data["environments"].(map[string]any)[envKey] = map[string]any{"runtime": "runtime/" + envKey, "match": match}
	}
	m, err := manifest.LoadData(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestInventoryFromIntelUnified(t *testing.T) {
	inv := intelInventory(6 << 30)
	if len(inv.Devices) != 2 {
		t.Fatalf("devices = %d", len(inv.Devices))
	}
	d := inv.Devices[0]
	if d.Kind != "ze" || d.Vendor != "intel" || d.Accel != "xelp" || !d.UnifiedMemory || d.FormFactor != "integrated" {
		t.Fatalf("intel device = %+v", d)
	}
	if d.MemoryTotalBytes != 8<<30 || d.MemoryFreeBytes != 6<<30 {
		t.Fatalf("intel memory = %+v", d)
	}
	if len(d.Runtimes) != 1 || d.Runtimes[0].Name != "ze" {
		t.Fatalf("intel runtimes = %+v", d.Runtimes)
	}
	if inv.Vendor != "intel" || inv.Accel != "xelp" || inv.RuntimeTag != "ze" || len(inv.Runtimes) != 1 {
		t.Fatalf("inventory = %+v", inv)
	}
}

func TestPlacementIntelUnifiedMemory(t *testing.T) {
	envKey := preflight.HostEnvKeyForAccel("intel", "xelp", "ze", "windows", "amd64", "312")
	m := placementManifest(t, []string{envKey}, map[string]any{"min_vram_mib": 5120})
	inv := intelInventory(8 << 30)
	req := placementFor("intel/demo:1.0.0", m, inv, "", 512)
	if !req.GPUCompatible || len(req.GPUs) != 1 || req.GPUs[0] != "0" {
		t.Fatalf("intel placement = %+v", req)
	}
	if req.CPUCompatible || req.CPUAdmitted {
		t.Fatalf("CPU must not be admitted while Intel GPU runtime matches: %+v", req)
	}
	if req.GPUCells[0] != envKey {
		t.Fatalf("cells = %v", req.GPUCells)
	}
	// Insufficient GPU-usable shared memory must not fall back to CPU.
	req = placementFor("intel/demo:1.0.0", m, intelInventory(2<<30), "", 512)
	if len(req.GPUs) != 0 || req.Reason != reasonResourceExhausted {
		t.Fatalf("exhausted intel placement = %+v", req)
	}
}

func TestPlacementIntelCrossArchExplicitFallback(t *testing.T) {
	envKey := "xelpg-ze-windows-x86_64-py312"
	match := map[string]any{
		"vendor": "intel", "accel": []any{"xelp", "xelpg"}, "runtime": "ze",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}
	m := intelPlacementManifest(t, envKey, match, map[string]any{"min_vram_mib": 5120})
	inv := intelInventory(8 << 30)
	inv.HostOS, inv.HostArch = "windows", "amd64"
	req := placementFor("intel/demo:1.0.0", m, inv, "", 512)
	if !req.GPUCompatible || len(req.GPUs) != 1 || len(req.GPUCells) != 1 || req.GPUCells[0] != envKey {
		t.Fatalf("cross-arch Intel placement = %+v", req)
	}

	// Same bundle without xelp in its explicit accel list must not match.
	strict := intelPlacementManifest(t, envKey, map[string]any{
		"vendor": "intel", "accel": "xelpg", "runtime": "ze",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, map[string]any{"min_vram_mib": 5120})
	req = placementFor("intel/demo:1.0.0", strict, inv, "", 512)
	if req.GPUCompatible || req.CPUCompatible {
		t.Fatalf("strict xelpg placement = %+v", req)
	}
}

func TestPlanLockedIntelRuntimeVisibility(t *testing.T) {
	envKey := preflight.HostEnvKeyForAccel("intel", "xelp", "ze", "windows", "amd64", "312")
	m := placementManifest(t, []string{envKey}, map[string]any{"min_vram_mib": 4096})
	inv := intelInventory(8 << 30)
	inv.HostOS, inv.HostArch = "windows", "amd64"
	s := &Scheduler{opts: SchedulerOptions{VRAMHeadroomMiB: 512}}
	plan, err := s.planLocked("intel/demo:1.0.0", BundleInfo{Manifest: m}, inv)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Env) != 1 || plan.Env[0] != "ZE_AFFINITY_MASK=0" {
		t.Fatalf("intel ze visibility = %v", plan.Env)
	}
}

func TestPlanLockedIntelSyclVisibility(t *testing.T) {
	envKey := preflight.HostEnvKeyForAccel("intel", "xelp", "sycl", "windows", "amd64", "312")
	m := placementManifest(t, []string{envKey}, map[string]any{"min_vram_mib": 4096})
	inv := inventoryFromFor([]gpu.Device{{
		Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
		Accel: "xelp", RuntimeTag: "sycl", FormFactor: "integrated", UnifiedMemory: true,
		Runtimes:    []gpu.RuntimeCapability{{Name: "sycl", Version: "2026.2"}},
		MemoryTotal: 8 << 30, MemoryFree: 8 << 30,
	}}, "", "windows", "amd64")
	inv.Vendor, inv.Accel, inv.RuntimeTag = "intel", "xelp", "sycl"
	inv.Runtimes = []gpu.RuntimeCapability{{Name: "sycl", Version: "2026.2"}}
	s := &Scheduler{opts: SchedulerOptions{VRAMHeadroomMiB: 512}}
	plan, err := s.planLocked("intel/demo:1.0.0", BundleInfo{Manifest: m}, inv)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Env) != 1 || plan.Env[0] != "ONEAPI_DEVICE_SELECTOR=level_zero:0" {
		t.Fatalf("intel sycl visibility = %v", plan.Env)
	}
}

func TestPlanLockedIntelWSLMultiRuntimeSycl(t *testing.T) {
	envKey := preflight.HostEnvKeyForAccel("intel", "xelp", "sycl", "linux", "amd64", "312")
	m := intelPlacementManifest(t, envKey, map[string]any{
		"vendor": "intel", "accel": "xelp", "runtime": "sycl",
		"os": "linux", "arch": "x86_64", "python_abi": "312",
	}, map[string]any{"min_vram_mib": 4096})
	inv := inventoryFromFor([]gpu.Device{{
		Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
		Accel: "xelp", RuntimeTag: "ze", FormFactor: "integrated", UnifiedMemory: true,
		Runtimes:    []gpu.RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.3.1"}},
		MemoryTotal: 8 << 30, MemoryFree: 8 << 30,
	}}, "", "linux", "amd64")
	inv.Vendor, inv.Accel, inv.RuntimeTag = "intel", "xelp", "ze"
	inv.Runtimes = []gpu.RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.3.1"}}
	s := &Scheduler{opts: SchedulerOptions{VRAMHeadroomMiB: 512}}
	plan, err := s.planLocked("intel/demo:1.0.0", BundleInfo{Manifest: m}, inv)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Env) != 1 || plan.Env[0] != "ONEAPI_DEVICE_SELECTOR=level_zero:0" {
		t.Fatalf("wsl intel sycl visibility = %v", plan.Env)
	}
}

func TestDevicesEndpointIntel(t *testing.T) {
	s := &Server{
		HostOS: "windows", HostArch: "amd64",
		GPU: func(context.Context) ([]gpu.Device, error) {
			return []gpu.Device{{
				Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
				Accel: "xelp", RuntimeTag: "ze", FormFactor: "integrated", UnifiedMemory: true,
				Runtimes:    []gpu.RuntimeCapability{{Name: "ze"}},
				MemoryTotal: 8 << 30, MemoryUsed: 1 << 30, MemoryFree: 7 << 30,
				DriverVersion: "32.0.101.7088",
			}}, nil
		},
	}
	rec, body := call(t, s.Handler(), http.MethodGet, "/api/v1/devices", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("devices = %d: %s", rec.Code, rec.Body.String())
	}
	devices := body["devices"].([]any)
	first := devices[0].(map[string]any)
	if first["kind"] != "ze" || first["vendor"] != "intel" || first["accel"] != "xelp" ||
		first["unified_memory"] != true || first["form_factor"] != "integrated" {
		t.Fatalf("intel device payload = %v", first)
	}
	runtimes, _ := first["runtimes"].([]any)
	if len(runtimes) != 1 || runtimes[0].(map[string]any)["name"] != "ze" {
		t.Fatalf("intel runtimes payload = %v", first["runtimes"])
	}
}
