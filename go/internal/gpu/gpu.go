// Package gpu implements model-agnostic GPU inventory probing.
package gpu

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// RuntimeCapability is one execution runtime available on a device. Name is
// the canonical runtime family (cuda, rocm, ze, sycl, ...); Version is
// optional and runtime-specific (for example "130", "102", "2026.2").
type RuntimeCapability struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// Device is one accelerator visible to the host. Vendor/Kind/Accel are set by
// vendor-specific probes; NVIDIA keeps "nvidia"/"cuda".
type Device struct {
	Index         int                 `json:"index"`
	Name          string              `json:"name"`
	Vendor        string              `json:"vendor,omitempty"`
	Kind          string              `json:"kind,omitempty"`
	Accel         string              `json:"accel,omitempty"`
	RuntimeTag    string              `json:"-"`
	FormFactor    string              `json:"form_factor,omitempty"` // integrated | discrete
	UnifiedMemory bool                `json:"unified_memory,omitempty"`
	Runtimes      []RuntimeCapability `json:"runtimes,omitempty"`
	MemoryTotal   int64               `json:"memory_total_bytes"`
	MemoryUsed    int64               `json:"memory_used_bytes"`
	MemoryFree    int64               `json:"memory_free_bytes"`

	UtilizationGPU    *int     `json:"utilization_gpu_pct,omitempty"`
	UtilizationMemory *int     `json:"utilization_memory_pct,omitempty"`
	TemperatureC      *int     `json:"temperature_c,omitempty"`
	PowerDrawW        *float64 `json:"power_draw_w,omitempty"`
	PowerLimitW       *float64 `json:"power_limit_w,omitempty"`
	FanSpeedPct       *int     `json:"fan_speed_pct,omitempty"`
	ClockGraphicsMHz  *int     `json:"clock_graphics_mhz,omitempty"`
	ClockMemoryMHz    *int     `json:"clock_memory_mhz,omitempty"`
	DriverVersion     string   `json:"driver_version,omitempty"`
	PersistenceMode   string   `json:"persistence_mode,omitempty"`
	ComputeMode       string   `json:"compute_mode,omitempty"`
	ComputeCap        string   `json:"compute_cap,omitempty"`
	// UUID is the physical GPU UUID used for internal device identity. It is
	// deliberately not exposed by the management API.
	UUID string `json:"-"`
	// CUDARaw is the raw driver-supported CUDA version (for example "13.1")
	// from the static probe when available.
	CUDARaw string `json:"-"`
	// nvmlHandle is the NVML device handle for the in-process fast path. It is
	// invalidated whenever the static snapshot is refreshed.
	nvmlHandle uintptr
	// memoryAuthoritative marks devices whose memory fields come from the GPU
	// runtime/driver itself (for example Intel WDDM shared-memory budget).
	// Unified-memory host-pool filling must not overwrite them.
	memoryAuthoritative bool
}

// RuntimeCapabilities returns the de-duplicated runtime capabilities across
// devices, preserving discovery order.
func RuntimeCapabilities(devices []Device) []RuntimeCapability {
	seen := map[string]bool{}
	var out []RuntimeCapability
	add := func(c RuntimeCapability) {
		if c.Name == "" {
			return
		}
		key := strings.ToLower(c.Name) + "\x00" + c.Version
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, c)
	}
	for _, d := range devices {
		if len(d.Runtimes) > 0 {
			for _, c := range d.Runtimes {
				add(c)
			}
			continue
		}
		switch {
		case strings.EqualFold(d.Vendor, "nvidia") || strings.EqualFold(d.Kind, "cuda"):
			add(RuntimeCapability{Name: "cuda", Version: strings.TrimSpace(d.RuntimeTag)})
		case strings.EqualFold(d.Vendor, "amd") || strings.EqualFold(d.Kind, "rocm"):
			add(RuntimeCapability{Name: "rocm", Version: strings.TrimSpace(d.RuntimeTag)})
		case strings.EqualFold(d.Vendor, "intel"):
			tag := strings.ToLower(strings.TrimSpace(d.RuntimeTag))
			if tag == "" {
				// No Intel runtime initialized: never advertise a fabricated
				// runtime family from hardware presence alone.
				break
			}
			switch {
			case tag == "ze" || (strings.HasPrefix(tag, "ze") && validRuntimeVersion(tag[2:])):
				version := ""
				if strings.HasPrefix(tag, "ze") && len(tag) > 2 {
					version = tag[2:]
				}
				add(RuntimeCapability{Name: "ze", Version: version})
			case tag == "sycl" || (strings.HasPrefix(tag, "sycl") && validRuntimeVersion(tag[4:])):
				version := ""
				if strings.HasPrefix(tag, "sycl") && len(tag) > 4 {
					version = tag[4:]
				}
				add(RuntimeCapability{Name: "sycl", Version: version})
			default:
				add(RuntimeCapability{Name: tag})
			}
		}
	}
	return out
}

const queryFields = "index,name,memory.total,memory.used,memory.free,utilization.gpu,utilization.memory,temperature.gpu,power.draw,power.limit,fan.speed,clocks.current.graphics,clocks.current.memory,driver_version,persistence_mode,compute_mode,compute_cap,uuid"

// Probe queries nvidia-smi. It works on Linux, WSL2, and Windows hosts that
// expose nvidia-smi in PATH.
func Probe(ctx context.Context) ([]Device, error) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, SMIPath(), "--query-gpu="+queryFields, "--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil, fmt.Errorf("nvidia-smi: %w", err)
	}
	devices, err := Parse(string(out))
	if err != nil {
		return nil, err
	}
	return fillUnifiedMemory(devices), nil
}

// probeHostProcess probes through the platform fallback path. Callers normally
// use ProbeHost, which caches static metadata and uses the in-process NVML
// fast path first; the fallback starts from OS-native adapter enumeration
// where available and only probes detected vendors.
func probeHostProcess(ctx context.Context) ([]Device, error) {
	return probeHostFallback(ctx)
}

// VisibilityEnv returns the vendor-specific device visibility environment used
// by the scheduler when it starts a resident on selected devices.
func VisibilityEnv(vendor string, ids []string) []string {
	joined := strings.Join(ids, ",")
	if strings.EqualFold(strings.TrimSpace(vendor), "amd") {
		return []string{"HIP_VISIBLE_DEVICES=" + joined, "ROCR_VISIBLE_DEVICES=" + joined}
	}
	return []string{"CUDA_VISIBLE_DEVICES=" + joined}
}

// VisibilityEnvForRuntime returns the runtime-owned device visibility
// environment for an accelerator runtime token (for example ze, sycl20262).
// The environment variable names belong to the runtime, not to the scheduler.
func VisibilityEnvForRuntime(runtime string, ids []string) []string {
	joined := strings.Join(ids, ",")
	name := strings.ToLower(strings.TrimSpace(runtime))
	switch {
	case name == "ze" || (strings.HasPrefix(name, "ze") && validRuntimeVersion(name[2:])):
		return []string{"ZE_AFFINITY_MASK=" + joined}
	case name == "sycl" || (strings.HasPrefix(name, "sycl") && validRuntimeVersion(name[4:])):
		return []string{"ONEAPI_DEVICE_SELECTOR=level_zero:" + joined}
	}
	return nil
}

func validRuntimeVersion(v string) bool {
	if v == "" {
		return false
	}
	for _, r := range v {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return !strings.HasPrefix(v, ".") && !strings.HasSuffix(v, ".") && !strings.Contains(v, "..")
}

// DriverVersion returns the installed NVIDIA driver version.
func DriverVersion(ctx context.Context) (string, error) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, SMIPath(), "--query-gpu=driver_version", "--format=csv,noheader").Output()
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	return line, nil
}

// CUDAVersion returns the CUDA version supported by the installed driver
// (from the nvidia-smi header, e.g. "13.1").
func CUDAVersion(ctx context.Context) (string, error) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, SMIPath()).Output()
	if err != nil {
		return "", err
	}
	return ParseCUDAVersion(string(out)), nil
}

// ParseCUDAVersion extracts the driver's CUDA version from nvidia-smi output.
// Classic drivers print "CUDA Version: 12.4"; newer Windows/WSL drivers print
// "CUDA UMD Version: 13.3" instead.
func ParseCUDAVersion(out string) string {
	keys := []string{"CUDA UMD Version:", "CUDA Version:"}
	for _, line := range strings.Split(out, "\n") {
		for _, key := range keys {
			idx := strings.Index(line, key)
			if idx < 0 {
				continue
			}
			rest := strings.Trim(strings.TrimSpace(line[idx+len(key):]), "| ")
			if fields := strings.Fields(rest); len(fields) > 0 {
				return fields[0]
			}
		}
	}
	return ""
}

// SMIPath resolves the probe binary. Services on WSL2 get a minimal PATH
// that omits /usr/lib/wsl/lib, so fall back to the standard driver mount.
func SMIPath() string {
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		return p
	}
	candidates := []string{"/usr/lib/wsl/lib/nvidia-smi", `C:\Windows\System32\nvidia-smi.exe`}
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		candidates = append([]string{filepath.Join(root, "System32", "nvidia-smi.exe")}, candidates...)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return "nvidia-smi"
}

// Process is one CUDA compute process reported by nvidia-smi.
type Process struct {
	PID         int    `json:"pid"`
	Name        string `json:"name"`
	MemoryBytes int64  `json:"memory_bytes"`
}

// Processes lists CUDA compute processes and their device memory usage.
func Processes(ctx context.Context) ([]Process, error) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, SMIPath(), "--query-compute-apps=pid,process_name,used_memory", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil, fmt.Errorf("nvidia-smi processes: %w", err)
	}
	return ParseProcesses(string(out)), nil
}

// ParseProcesses parses `--query-compute-apps` output; malformed rows are skipped.
func ParseProcesses(out string) []Process {
	var procs []Process
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, ",", 3)
		if len(fields) < 3 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil {
			continue
		}
		memMiB, err := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
		if err != nil {
			continue
		}
		procs = append(procs, Process{
			PID: pid, Name: strings.TrimSpace(fields[1]), MemoryBytes: memMiB * 1024 * 1024,
		})
	}
	return procs
}

// Parse parses nvidia-smi CSV output. Values are MiB and converted to bytes.
// Memory columns may be unavailable on unified-memory SoCs (GB10 and other
// UMA parts report [N/A] or Not Supported); such a device is kept with
// UnifiedMemory=true and its memory pool is filled from HostMemory later. The
// extended telemetry columns are optional so older/limited drivers still parse.
func Parse(out string) ([]Device, error) {
	var devices []Device
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) < 5 {
			return nil, fmt.Errorf("unexpected nvidia-smi line: %q", line)
		}
		index, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil {
			return nil, fmt.Errorf("gpu index: %w", err)
		}
		total, totalOK, err := parseMemoryField(fields[2])
		if err != nil {
			return nil, err
		}
		used, usedOK, err := parseMemoryField(fields[3])
		if err != nil {
			return nil, err
		}
		free, freeOK, err := parseMemoryField(fields[4])
		if err != nil {
			return nil, err
		}
		dev := Device{
			Index: index, Name: strings.TrimSpace(fields[1]),
			Vendor: "nvidia", Kind: "cuda",
		}
		unified := !totalOK || total == 0
		dev.UnifiedMemory = unified
		if !unified {
			dev.MemoryTotal = total
			if usedOK {
				dev.MemoryUsed = used
			}
			if freeOK {
				dev.MemoryFree = free
			} else if usedOK && used <= total {
				dev.MemoryFree = total - used
			}
		}
		if len(fields) >= 16 {
			dev.UtilizationGPU = optInt(fields[5])
			dev.UtilizationMemory = optInt(fields[6])
			dev.TemperatureC = optInt(fields[7])
			dev.PowerDrawW = optFloat(fields[8])
			dev.PowerLimitW = optFloat(fields[9])
			dev.FanSpeedPct = optInt(fields[10])
			dev.ClockGraphicsMHz = optInt(fields[11])
			dev.ClockMemoryMHz = optInt(fields[12])
			dev.DriverVersion = optString(fields[13])
			dev.PersistenceMode = optString(fields[14])
			dev.ComputeMode = optString(fields[15])
		}
		if len(fields) >= 17 {
			dev.ComputeCap = optString(fields[16])
			if dev.ComputeCap != "" {
				dev.Accel = strings.ReplaceAll(dev.ComputeCap, ".", "")
			}
		}
		if len(fields) >= 18 {
			dev.UUID = optString(fields[17])
		}
		devices = append(devices, dev)
	}
	return devices, nil
}

func parseMemoryField(raw string) (int64, bool, error) {
	if isUnavailableField(raw) {
		return 0, false, nil
	}
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("gpu memory %q: %w", raw, err)
	}
	return v * 1024 * 1024, true, nil
}

func isUnavailableField(raw string) bool {
	s := strings.ToLower(strings.Trim(strings.TrimSpace(raw), "[]"))
	switch s {
	case "", "n/a", "not supported", "unknown":
		return true
	}
	return false
}

// fillUnifiedMemory fills shared-memory devices from the authoritative host
// memory snapshot. Dedicated-memory devices are left untouched.
func fillUnifiedMemory(devices []Device) []Device {
	for _, d := range devices {
		if d.UnifiedMemory {
			return fillUnifiedMemoryWith(devices, HostMemory())
		}
	}
	return devices
}

func fillUnifiedMemoryWith(devices []Device, mem MemorySnapshot) []Device {
	if len(devices) == 0 || mem.Total <= 0 {
		return devices
	}
	out := make([]Device, len(devices))
	copy(out, devices)
	for i := range out {
		if !out[i].UnifiedMemory || out[i].memoryAuthoritative {
			continue
		}
		out[i].MemoryTotal = mem.Total
		out[i].MemoryUsed = mem.Used
		out[i].MemoryFree = mem.Available
	}
	return out
}

func optString(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "N/A") || strings.HasPrefix(s, "[") {
		return ""
	}
	return s
}

func optInt(raw string) *int {
	if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
		return &v
	}
	return nil
}

func optFloat(raw string) *float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
		return &v
	}
	return nil
}
