package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

func unifiedSocInventory(free int64) DeviceInventory {
	return testInventoryFrom([]gpu.Device{{
		Index: 0, Name: "NVIDIA GB10", Vendor: "nvidia", Kind: "cuda",
		Accel: "121", ComputeCap: "12.1", UnifiedMemory: true,
		MemoryTotal: 128 << 30, MemoryUsed: (128 << 30) - free, MemoryFree: free,
	}}, "")
}

func TestPlacementUnifiedSoCSharedMemoryPool(t *testing.T) {
	envKey := preflight.HostEnvKeyForOS("121", "130", "linux", "amd64", "312")
	m := placementManifest(t, []string{envKey}, map[string]any{"min_vram_mib": 65536})
	req := placementFor("xym/gb10:1.0.0", m, unifiedSocInventory(100<<30), "130", 512)
	if !req.GPUCompatible || len(req.GPUs) != 1 || req.GPUs[0] != "0" {
		t.Fatalf("unified placement = %+v", req)
	}
	if req.CPUCompatible || req.CPUAdmitted {
		t.Fatalf("CPU must not be a candidate for a compatible GPU runtime: %+v", req)
	}

	// Insufficient shared pool must not fall back to CPU.
	req = placementFor("xym/gb10:1.0.0", m, unifiedSocInventory(8<<30), "130", 512)
	if len(req.GPUs) != 0 || req.Reason != reasonResourceExhausted {
		t.Fatalf("exhausted unified placement = %+v", req)
	}
}

func TestPlacementUnifiedSoCSharedPoolIsCumulative(t *testing.T) {
	envKey := preflight.HostEnvKeyForOS("121", "130", "linux", "amd64", "312")
	m := placementManifest(t, []string{envKey}, map[string]any{"min_vram_mib": 4096, "gpu_count": 2})
	devices := func(free int64) DeviceInventory {
		return testInventoryFrom([]gpu.Device{
			{Index: 0, Name: "SoC GPU0", Vendor: "nvidia", Kind: "cuda", Accel: "121", ComputeCap: "12.1", UnifiedMemory: true, MemoryTotal: 128 << 30, MemoryFree: free, MemoryUsed: (128 << 30) - free},
			{Index: 1, Name: "SoC GPU1", Vendor: "nvidia", Kind: "cuda", Accel: "121", ComputeCap: "12.1", UnifiedMemory: true, MemoryTotal: 128 << 30, MemoryFree: free, MemoryUsed: (128 << 30) - free},
		}, "")
	}
	req := placementFor("xym/gb10:1.0.0", m, devices(6<<30), "130", 512)
	if len(req.GPUs) != 0 || req.Reason != reasonResourceExhausted {
		t.Fatalf("two unified GPUs must consume one shared pool: %+v", req)
	}
	req = placementFor("xym/gb10:1.0.0", m, devices(10<<30), "130", 512)
	if len(req.GPUs) != 2 || req.GPUs[0] != "0" || req.GPUs[1] != "1" {
		t.Fatalf("cumulative unified placement = %+v", req)
	}
}

func TestDevicesEndpointUnifiedNVIDIA(t *testing.T) {
	s := &Server{
		GPU: func(context.Context) ([]gpu.Device, error) {
			return []gpu.Device{{
				Index: 0, Name: "NVIDIA GB10", Vendor: "nvidia", Kind: "cuda",
				Accel: "121", ComputeCap: "12.1", UnifiedMemory: true,
				MemoryTotal: 128 << 30, MemoryFree: 100 << 30, MemoryUsed: 28 << 30,
			}}, nil
		},
	}
	rec, body := call(t, s.Handler(), http.MethodGet, "/api/v1/devices", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("devices = %d: %s", rec.Code, rec.Body.String())
	}
	first := body["devices"].([]any)[0].(map[string]any)
	if first["unified_memory"] != true || first["name"] != "NVIDIA GB10" {
		t.Fatalf("unified device payload = %v", first)
	}
}

func TestPreloadUnifiedSharedPoolCumulativeCapacity(t *testing.T) {
	total := int64(128 << 30)
	s := &Server{
		GPU: func(context.Context) ([]gpu.Device, error) {
			return []gpu.Device{
				{Index: 0, Name: "SoC GPU0", Vendor: "nvidia", Kind: "cuda", Accel: "121", ComputeCap: "12.1", UnifiedMemory: true, MemoryTotal: total},
				{Index: 1, Name: "SoC GPU1", Vendor: "nvidia", Kind: "cuda", Accel: "121", ComputeCap: "12.1", UnifiedMemory: true, MemoryTotal: total},
			}, nil
		},
		gpuStaticProbe: func() *preflight.GpuInfo { return nil },
	}
	if err := s.checkPreloadVRAM(BundleInfo{MinVRAMMiB: 60 * 1024, GPUCount: 2}); err != nil {
		t.Fatalf("two 60 GiB unified GPUs fit 128 GiB pool: %v", err)
	}
	err := s.checkPreloadVRAM(BundleInfo{MinVRAMMiB: 100 * 1024, GPUCount: 2})
	if err == nil || !strings.Contains(err.Error(), "only 1 match") {
		t.Fatalf("two 100 GiB unified GPUs must not fit one 128 GiB pool: %v", err)
	}
}

func TestReservedInventoryUnifiedSubtractsSharedPoolOnce(t *testing.T) {
	s := NewScheduler(nil, SchedulerOptions{})
	inv := DeviceInventory{Devices: []DeviceInfo{
		{ID: "0", Kind: "cuda", UnifiedMemory: true, MemoryFreeBytes: 100 << 30},
		{ID: "1", Kind: "cuda", MemoryFreeBytes: 100 << 30},
		{ID: "cpu", Kind: "cpu", MemoryFreeBytes: 100 << 30},
	}}
	s.residents["unified"] = &resident{ref: "unified", state: residentStarting, devices: []string{"0"}, vramMiB: 4096}
	s.mu.Lock()
	got := s.reservedInventoryLocked(inv)
	s.mu.Unlock()
	if got.Devices[0].MemoryFreeBytes != 96<<30 {
		t.Fatalf("unified GPU free = %d", got.Devices[0].MemoryFreeBytes)
	}
	if got.Devices[1].MemoryFreeBytes != 100<<30 {
		t.Fatalf("dedicated GPU must not share the unified reservation: %d", got.Devices[1].MemoryFreeBytes)
	}
	if got.Devices[2].MemoryFreeBytes != 96<<30 {
		t.Fatalf("CPU view must reflect the same shared pool: %d", got.Devices[2].MemoryFreeBytes)
	}
	if inv.Devices[0].MemoryFreeBytes != 100<<30 || inv.Devices[2].MemoryFreeBytes != 100<<30 {
		t.Fatal("reserved inventory mutated the original")
	}
}
