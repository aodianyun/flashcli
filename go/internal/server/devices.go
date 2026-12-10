package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// DeviceInfo is one schedulable device: an NVIDIA GPU, an AMD GPU, or the CPU.
type DeviceInfo struct {
	Kind             string `json:"kind"` // cuda | rocm | cpu
	Vendor           string `json:"vendor,omitempty"`
	ID               string `json:"id"`
	Name             string `json:"name,omitempty"`
	Accel            string `json:"accel,omitempty"` // gfx1151 for AMD
	UnifiedMemory    bool   `json:"unified_memory,omitempty"`
	MemoryTotalBytes int64  `json:"memory_total_bytes,omitempty"`
	MemoryUsedBytes  int64  `json:"memory_used_bytes,omitempty"`
	MemoryFreeBytes  int64  `json:"memory_free_bytes,omitempty"`
	ComputeCap       string `json:"compute_cap,omitempty"`
	DriverVersion    string `json:"driver_version,omitempty"`
	Cores            int    `json:"cores,omitempty"`
	Threads          int    `json:"threads,omitempty"`
}

// DeviceInventory is the device and memory picture visible to the daemon.
// Windows-native backends remain out of scope.
type DeviceInventory struct {
	Devices                []DeviceInfo `json:"devices"`
	GPUError               string       `json:"gpu_error,omitempty"`
	Vendor                 string       `json:"vendor,omitempty"`
	Accel                  string       `json:"accel,omitempty"`
	RuntimeTag             string       `json:"runtime_tag,omitempty"`
	CUDATag                string       `json:"cuda_tag,omitempty"`
	CPUModel               string       `json:"cpu_model,omitempty"`
	MemoryTotalBytes       int64        `json:"memory_total_bytes,omitempty"`
	MemoryFreeBytes        int64        `json:"memory_free_bytes,omitempty"`
	MemoryUsedBytes        int64        `json:"memory_used_bytes,omitempty"`
	CgroupMemoryLimitBytes int64        `json:"cgroup_memory_limit_bytes,omitempty"`
	CgroupMemoryUsedBytes  int64        `json:"cgroup_memory_used_bytes,omitempty"`
	CgroupCPUCores         float64      `json:"cgroup_cpu_cores,omitempty"`
	// GPUUUIDs is internal device-identity input. Do not expose it in the API.
	GPUUUIDs []string `json:"-"`
}

// ResourceRequirement is the placement answer for one cached serve bundle. It
// answers "can this ref run here, and on which devices?" without starting a
// process.
type ResourceRequirement struct {
	Model         string   `json:"model"`
	Ref           string   `json:"-"`
	GPUCount      int      `json:"gpu_count"`
	MinVRAMMiB    int64    `json:"min_vram_mib"`
	MinRAMMiB     int64    `json:"min_ram_mib"`
	GPUCompatible bool     `json:"gpu_compatible"`
	GPUCells      []string `json:"gpu_cells,omitempty"`
	GPUs          []string `json:"gpus,omitempty"`
	CPUCompatible bool     `json:"cpu_compatible"`
	CPUAdmitted   bool     `json:"cpu_admitted"`
	Reason        string   `json:"reason,omitempty"`
}

const (
	reasonNoCompatibleRuntime = "no_compatible_runtime"
	reasonResourceExhausted   = "resource_exhausted"
)

// devicesResponse adds the configured headroom to the raw inventory.
type devicesResponse struct {
	DeviceInventory
	VRAMHeadroomMiB int64 `json:"vram_headroom_mib"`
}

// schedulerResponse is the scheduler-side view exposed at /api/v1/scheduler.
type schedulerResponse struct {
	Slots           map[string]int        `json:"slots"`
	Resident        []InstanceInfo        `json:"resident"`
	Queue           []string              `json:"queue"`
	Reservations    []ResidentInfo        `json:"reservations"`
	ActiveLeases    int                   `json:"active_leases"`
	Waiters         int                   `json:"waiters"`
	VRAMHeadroomMiB int64                 `json:"vram_headroom_mib"`
	Requirements    []ResourceRequirement `json:"requirements"`
}

const (
	// defaultVRAMHeadroomMiB is the safety margin added to a declared
	// resources.min_vram_mib (which is the measured peak VRAM).
	defaultVRAMHeadroomMiB int64 = 512
	// legacyVRAMFloorMiB is the conservative requirement used when a bundle
	// does not declare resources.min_vram_mib at all. Legacy bundles are only
	// admitted when a GPU has this much free memory.
	legacyVRAMFloorMiB int64 = 6144
)

// vramNeedMiB returns the free VRAM a placement needs per GPU. A declared
// min_vram_mib is the measured peak, so only the small headroom is added. A
// legacy bundle without a declaration falls back to the conservative floor
// (an explicit headroom of 0 disables the reservation).
func vramNeedMiB(minVRAMMiB, headroomMiB int64) int64 {
	if minVRAMMiB > 0 {
		return minVRAMMiB + headroomMiB
	}
	if headroomMiB <= 0 {
		return 0
	}
	if headroomMiB < legacyVRAMFloorMiB {
		return legacyVRAMFloorMiB
	}
	return headroomMiB
}

func (s *Server) vramHeadroomMiB() int64 {
	if s.VRAMHeadroomMiB > 0 {
		return int64(s.VRAMHeadroomMiB)
	}
	if raw := strings.TrimSpace(os.Getenv("FLASHCLI_VRAM_HEADROOM_MIB")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v >= 0 {
			return v
		}
	}
	return defaultVRAMHeadroomMiB
}

// inventory probes the devices visible to the daemon: NVIDIA/AMD GPUs plus
// CPU/RAM and cgroup limits. A GPU probe failure is reported, not fatal: CPU
// remains usable.
func (s *Server) inventory(ctx context.Context) DeviceInventory {
	var devices []gpu.Device
	gpuErr := ""
	if s.GPU != nil {
		out, err := s.GPU(ctx)
		if err != nil {
			gpuErr = err.Error()
			// The probe error is otherwise invisible: placement silently falls
			// back to CPU, which on a machine that does have an accelerator
			// (a non-NVIDIA vendor, a driver mount missing at boot, a permission
			// problem) removes VRAM accounting entirely.
			s.gpuWarnOnce.Do(func() {
				log.Printf("gpu probe unavailable (%v); scheduling without accelerator telemetry", err)
			})
		} else {
			devices = out
		}
	}
	inv := inventoryFrom(devices, gpuErr)
	amdDevice := false
	for _, d := range devices {
		if strings.EqualFold(d.Vendor, "amd") || strings.EqualFold(d.Kind, "rocm") {
			amdDevice = true
			inv.Vendor = "amd"
			if d.Accel != "" {
				inv.Accel = d.Accel
			}
			if d.RuntimeTag != "" {
				inv.RuntimeTag = d.RuntimeTag
			}
			break
		}
	}
	if amdDevice {
		// The AMD probe already carries the runtime tag; avoid a second
		// vendor probe pass on the scheduler hot path.
		for i := range inv.Devices {
			if inv.Devices[i].Kind == "rocm" && inv.Devices[i].Accel == "" {
				inv.Devices[i].Accel = inv.Accel
			}
		}
		return inv
	}
	info := preflight.DetectGPU()
	if info != nil {
		inv.Vendor = info.Vendor
		inv.Accel = info.Accel
		inv.RuntimeTag = info.RuntimeTag
		inv.CUDATag = info.CudaTag
		for i := range inv.Devices {
			if info.Vendor == "nvidia" && inv.Devices[i].Kind == "cuda" && inv.Devices[i].ComputeCap == "" && inv.Devices[i].ID == "0" {
				inv.Devices[i].ComputeCap = dotSM(info.SM)
			}
		}
	}
	return inv
}

func inventoryFrom(devices []gpu.Device, gpuErr string) DeviceInventory {
	inv := DeviceInventory{GPUError: gpuErr}
	for _, d := range devices {
		vendor := strings.ToLower(strings.TrimSpace(d.Vendor))
		if vendor == "" {
			vendor = "nvidia"
		}
		kind := strings.ToLower(strings.TrimSpace(d.Kind))
		if kind == "" {
			if vendor == "amd" {
				kind = "rocm"
			} else {
				kind = "cuda"
			}
		}
		accel := strings.TrimSpace(d.Accel)
		if accel == "" && kind == "rocm" {
			accel = strings.TrimSpace(d.ComputeCap)
		}
		inv.Devices = append(inv.Devices, DeviceInfo{
			Kind: kind, Vendor: vendor, ID: strconv.Itoa(d.Index), Name: d.Name,
			Accel: accel, UnifiedMemory: d.UnifiedMemory,
			MemoryTotalBytes: d.MemoryTotal, MemoryUsedBytes: d.MemoryUsed, MemoryFreeBytes: d.MemoryFree,
			ComputeCap: d.ComputeCap, DriverVersion: d.DriverVersion,
		})
		if strings.TrimSpace(d.UUID) != "" {
			inv.GPUUUIDs = append(inv.GPUUUIDs, d.UUID)
		}
	}

	model, threads, physical, _ := readCPUStatic()
	memTotal, memAvail, _, _ := readMemInfo()
	cgLimit, cgUsed := readCgroupMemory()
	cgCores := readCgroupCPUCores()

	total := int64(memTotal)
	available := int64(memAvail)
	if cgLimit > 0 && (total == 0 || cgLimit < total) {
		total = cgLimit
	}
	if cgLimit > 0 {
		cgFree := cgLimit - cgUsed
		if cgFree < 0 {
			cgFree = 0
		}
		if available == 0 || cgFree < available {
			available = cgFree
		}
	}
	if available > total && total > 0 {
		available = total
	}
	used := total - available
	if used < 0 {
		used = 0
	}
	inv.Devices = append(inv.Devices, DeviceInfo{
		Kind: "cpu", ID: "cpu", Name: model,
		MemoryTotalBytes: total, MemoryFreeBytes: available, MemoryUsedBytes: used,
		Cores: physical, Threads: threads,
	})
	inv.CPUModel = model
	inv.MemoryTotalBytes = total
	inv.MemoryFreeBytes = available
	inv.MemoryUsedBytes = used
	inv.CgroupMemoryLimitBytes = cgLimit
	inv.CgroupMemoryUsedBytes = cgUsed
	inv.CgroupCPUCores = cgCores
	return inv
}

// placementFor answers whether one bundle can run on this inventory. It never
// reserves anything; M3 adds live reservations and eviction.
func placementFor(refStr string, m *manifest.Manifest, inv DeviceInventory, cudaTag string, headroomMiB int64) ResourceRequirement {
	res := m.Resources()
	req := ResourceRequirement{
		Model: modelview.PublicModelID(modelview.Model{Ref: refStr}), Ref: refStr,
		GPUCount: res.GPUCount, MinVRAMMiB: res.MinVRAMMiB, MinRAMMiB: res.MinRAMMiB,
	}
	if req.GPUCount < 1 {
		req.GPUCount = 1
	}
	needBytes := vramNeedMiB(res.MinVRAMMiB, headroomMiB) * 1024 * 1024

	compatible, cells, cpuCompatible := runtimeCells(m, inv, cudaTag)
	req.GPUCells = cells
	req.GPUCompatible = len(compatible) > 0

	// CPU compatibility is a fact about the bundle, but CPU is admitted only
	// when no compatible GPU runtime exists.
	req.CPUCompatible = cpuCompatible

	if req.GPUCompatible {
		for _, d := range compatible {
			if d.MemoryFreeBytes < needBytes {
				continue
			}
			req.GPUs = append(req.GPUs, d.ID)
			if len(req.GPUs) == req.GPUCount {
				break
			}
		}
		if len(req.GPUs) < req.GPUCount {
			req.GPUs = nil
			req.Reason = reasonResourceExhausted
		}
		return req
	}

	// No compatible GPU runtime: CPU is the only placement candidate.
	if !req.CPUCompatible {
		req.Reason = reasonNoCompatibleRuntime
		return req
	}
	if res.MinRAMMiB > 0 {
		free := cpuFreeBytes(inv)
		if free < res.MinRAMMiB*1024*1024 {
			req.Reason = reasonResourceExhausted
			return req
		}
	}
	req.CPUAdmitted = true
	return req
}

// runtimeCells resolves the bundle's runtime environments against the visible
// devices: the GPU devices whose runtime key matches a cell, the matched cell
// names, and whether the host CPU key resolves to a cell. It is the single
// source for the GPU/CPU placement decision used by the scheduler and by
// preload admission.
func runtimeCells(m *manifest.Manifest, inv DeviceInventory, cudaTag string) (devices []DeviceInfo, cells []string, cpu bool) {
	if m == nil {
		return nil, nil, false
	}
	abi := m.PythonABIOrEmpty()
	for _, d := range inv.Devices {
		var key string
		if d.Vendor == "amd" || d.Kind == "rocm" {
			if d.Accel == "" || inv.RuntimeTag == "" {
				continue
			}
			key = preflight.HostEnvKeyForAccel("amd", d.Accel, inv.RuntimeTag, runtime.GOOS, runtime.GOARCH, abi)
		} else {
			if d.Kind != "cuda" || d.ComputeCap == "" {
				continue
			}
			key = preflight.HostEnvKeyFor(strings.ReplaceAll(d.ComputeCap, ".", ""), cudaTag, abi)
		}
		resolved, err := m.ResolveEnvKey(key)
		if err != nil || resolved == "" {
			continue
		}
		cells = append(cells, resolved)
		devices = append(devices, d)
	}
	cpuKey := preflight.HostEnvKey(nil, abi)
	resolvedCPU, cpuErr := m.ResolveEnvKey(cpuKey)
	return devices, cells, cpuErr == nil && resolvedCPU != ""
}

func cpuFreeBytes(inv DeviceInventory) int64 {
	for _, d := range inv.Devices {
		if d.Kind == "cpu" {
			return d.MemoryFreeBytes
		}
	}
	return inv.MemoryFreeBytes
}

// applyCPUPolicy enforces cpu_fallback=disabled. Compatibility stays visible,
// but CPU cannot be admitted when no GPU runtime matches.
func applyCPUPolicy(req *ResourceRequirement, disabled bool) {
	if !disabled || req.GPUCompatible {
		return
	}
	req.CPUAdmitted = false
	if req.Reason == "" {
		req.Reason = reasonNoCompatibleRuntime
	}
}

// placementRequirements inspects cached serve bundles. Bundle read failures are
// skipped: this endpoint is telemetry, not admission.
func (s *Server) placementRequirements(ctx context.Context, inv DeviceInventory) []ResourceRequirement {
	out := make([]ResourceRequirement, 0)
	if s.Source == nil {
		return out
	}
	models, err := s.Source.Models(ctx)
	if err != nil {
		return out
	}
	headroom := s.vramHeadroomMiB()
	for _, model := range models {
		if !model.Serve || model.CacheKey == "" {
			continue
		}
		root := filepath.Join(paths.Bundles(), filepath.FromSlash(model.CacheKey))
		m, err := manifest.Load(root)
		if err != nil {
			continue
		}
		req := placementFor(model.Ref, m, inv, inv.CUDATag, headroom)
		applyCPUPolicy(&req, s.CPUFallback == "disabled")
		out = append(out, req)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

func (s *Server) devices(w http.ResponseWriter, r *http.Request) {
	inv := s.inventory(r.Context())
	writeJSON(w, http.StatusOK, devicesResponse{DeviceInventory: inv, VRAMHeadroomMiB: s.vramHeadroomMiB()})
}

func (s *Server) scheduler(w http.ResponseWriter, r *http.Request) {
	used, maxLoaded := 0, 0
	if s.Manager != nil {
		used, maxLoaded = s.Manager.Slots()
	}
	inv := s.inventory(r.Context())
	snap := SchedulerSnapshot{Reservations: []ResidentInfo{}, Queue: []string{}}
	if s.Scheduler != nil {
		snap = s.Scheduler.Snapshot()
	}
	queue := make([]string, 0, len(snap.Queue))
	for _, refStr := range snap.Queue {
		queue = append(queue, modelIDForRef(refStr))
	}
	sort.Strings(queue)
	writeJSON(w, http.StatusOK, schedulerResponse{
		Slots:           map[string]int{"used": used, "max": maxLoaded},
		Resident:        s.loaded(),
		Queue:           queue,
		Reservations:    snap.Reservations,
		ActiveLeases:    snap.ActiveLeases,
		Waiters:         snap.Waiters,
		VRAMHeadroomMiB: s.vramHeadroomMiB(),
		Requirements:    s.placementRequirements(r.Context(), inv),
	})
}

func dotSM(sm string) string {
	sm = strings.TrimSpace(sm)
	if len(sm) == 3 {
		return sm[:2] + "." + sm[2:]
	}
	if len(sm) == 2 {
		return sm[:1] + "." + sm[1:]
	}
	return sm
}

func readCgroupMemory() (limit, used int64) {
	if blob, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		raw := strings.TrimSpace(string(blob))
		if raw != "" && raw != "max" {
			limit, _ = strconv.ParseInt(raw, 10, 64)
		}
		if blob, err := os.ReadFile("/sys/fs/cgroup/memory.current"); err == nil {
			used, _ = strconv.ParseInt(strings.TrimSpace(string(blob)), 10, 64)
		}
		return normalizeCgroupLimit(limit), used
	}
	if blob, err := os.ReadFile("/sys/fs/cgroup/memory/memory.limit_in_bytes"); err == nil {
		limit, _ = strconv.ParseInt(strings.TrimSpace(string(blob)), 10, 64)
	}
	if blob, err := os.ReadFile("/sys/fs/cgroup/memory/memory.usage_in_bytes"); err == nil {
		used, _ = strconv.ParseInt(strings.TrimSpace(string(blob)), 10, 64)
	}
	return normalizeCgroupLimit(limit), used
}

func normalizeCgroupLimit(v int64) int64 {
	if v <= 0 || v >= 1<<60 {
		return 0
	}
	return v
}

func readCgroupCPUCores() float64 {
	if blob, err := os.ReadFile("/sys/fs/cgroup/cpu.max"); err == nil {
		fields := strings.Fields(string(blob))
		if len(fields) >= 2 && fields[0] != "max" {
			quota, err1 := strconv.ParseFloat(fields[0], 64)
			period, err2 := strconv.ParseFloat(fields[1], 64)
			if err1 == nil && err2 == nil && quota > 0 && period > 0 {
				return quota / period
			}
		}
		return 0
	}
	quota, err1 := readInt64File("/sys/fs/cgroup/cpu/cpu.cfs_quota_us")
	period, err2 := readInt64File("/sys/fs/cgroup/cpu/cpu.cfs_period_us")
	if err1 == nil && err2 == nil && quota > 0 && period > 0 {
		return float64(quota) / float64(period)
	}
	return 0
}

func readInt64File(path string) (int64, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(blob)), 10, 64)
}
