package doctor

import (
	"context"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

func stubDoctor(t *testing.T, snap gpu.Snapshot, snapErr error) {
	t.Helper()
	oldSnap, oldPy, oldABI, oldCheck, oldIntelChecks := probeSnapshot, pythonDetailFn, pythonABIFn, runToolCheck, intelHostChecks
	t.Cleanup(func() {
		probeSnapshot, pythonDetailFn, pythonABIFn, runToolCheck, intelHostChecks = oldSnap, oldPy, oldABI, oldCheck, oldIntelChecks
	})
	probeSnapshot = func(context.Context) (gpu.Snapshot, error) { return snap, snapErr }
	pythonDetailFn = func() string { return "Python 3.12.3" }
	pythonABIFn = func() string { return "312" }
	runToolCheck = func(name string, _ ...string) Check { return Check{Name: name, OK: true, Detail: "stub"} }
	intelHostChecks = func(context.Context, []gpu.Device) []gpu.HostCheck { return nil }
}

func intelSnapshot() gpu.Snapshot {
	dev := gpu.Device{
		Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
		Accel: "xelp", RuntimeTag: "ze", FormFactor: "integrated", UnifiedMemory: true,
		Runtimes:    []gpu.RuntimeCapability{{Name: "ze"}},
		MemoryTotal: 8 << 30, MemoryUsed: 1 << 30, MemoryFree: 7 << 30,
		DriverVersion: "32.0.101.7088",
	}
	return gpu.Snapshot{Devices: []gpu.Device{dev}, Runtimes: dev.Runtimes}
}

func nvidiaSnapshot() gpu.Snapshot {
	dev := gpu.Device{
		Index: 0, Name: "NVIDIA Test GPU", Vendor: "nvidia", Kind: "cuda",
		Accel: "89", ComputeCap: "8.9", DriverVersion: "555.1",
		Runtimes: []gpu.RuntimeCapability{{Name: "cuda", Version: "130"}},
	}
	return gpu.Snapshot{Devices: []gpu.Device{dev}, Runtimes: dev.Runtimes}
}

func TestRunProbesForDetectedVendors(t *testing.T) {
	t.Run("intel", func(t *testing.T) {
		stubDoctor(t, intelSnapshot(), nil)
		report := ReportHost("1.2.3")
		checks := report.Checks
		if len(checks) == 0 || checks[0].Name != "flashcli-go" || !checks[0].OK || checks[0].Detail != "1.2.3" {
			t.Fatalf("first check = %+v", checks)
		}
		names := map[string]bool{}
		for _, c := range checks {
			names[c.Name] = true
			if c.Name == "" || c.Detail == "" {
				t.Fatalf("incomplete check: %+v", c)
			}
		}
		for _, want := range []string{"python3", "elf-inspector", "accelerator", "env-key"} {
			if !names[want] {
				t.Fatalf("missing probe %q", want)
			}
		}
		for _, unwanted := range []string{"nvidia-smi", "nvcc", "amd-smi", "rocminfo"} {
			if names[unwanted] {
				t.Fatalf("intel host must not probe %q: %v", unwanted, names)
			}
		}
		if report.Vendor != "intel" || report.Accel != "xelp" || report.RuntimeTag != "ze" ||
			!strings.HasPrefix(report.EnvKey, "xelp-ze-") || !strings.HasSuffix(report.EnvKey, "-py312") {
			t.Fatalf("intel report = %+v", report)
		}
		if report.MemoryTotalBytes != 8<<30 || report.MemoryFreeBytes != 7<<30 || report.MemoryUsedBytes != 1<<30 {
			t.Fatalf("intel memory = %+v", report)
		}
		if len(report.Warnings) != 0 {
			t.Fatalf("unexpected warnings: %v", report.Warnings)
		}
	})
	t.Run("nvidia", func(t *testing.T) {
		stubDoctor(t, nvidiaSnapshot(), nil)
		report := ReportHost("1.2.3")
		names := map[string]bool{}
		for _, c := range report.Checks {
			names[c.Name] = true
		}
		if !names["nvidia-smi"] || !names["nvcc"] {
			t.Fatalf("nvidia host missing vendor probes: %v", names)
		}
		if names["amd-smi"] || names["rocminfo"] {
			t.Fatalf("nvidia host must not probe AMD tools: %v", names)
		}
	})
	t.Run("cpu-unadapted", func(t *testing.T) {
		stubDoctor(t, gpu.Snapshot{}, nil)
		report := ReportHost("1.2.3")
		names := map[string]bool{}
		for _, c := range report.Checks {
			names[c.Name] = true
		}
		for _, unwanted := range []string{"nvidia-smi", "nvcc", "amd-smi", "rocminfo"} {
			if names[unwanted] {
				t.Fatalf("cpu host must not probe %q: %v", unwanted, names)
			}
		}
		var accel *Check
		for i := range report.Checks {
			if report.Checks[i].Name == "accelerator" {
				accel = &report.Checks[i]
			}
		}
		if accel == nil || accel.OK || !accel.Optional {
			t.Fatalf("cpu accelerator check = %+v", accel)
		}
	})
}

func TestVendorToolChecksOnlyForDetectedVendor(t *testing.T) {
	stubDoctor(t, gpu.Snapshot{}, nil)
	intel := vendorToolChecks(&preflight.GpuInfo{Vendor: "intel", Accel: "xelp"})
	if len(intel) != 0 {
		t.Fatalf("intel vendor tools = %+v, want none", intel)
	}
	if got := vendorToolChecks(nil); len(got) != 0 {
		t.Fatalf("unadapted vendor tools = %+v, want none", got)
	}
	nv := vendorToolChecks(&preflight.GpuInfo{Vendor: "nvidia", SM: "89"})
	if len(nv) != 2 || nv[0].Name != "nvidia-smi" || nv[1].Name != "nvcc" {
		t.Fatalf("nvidia tools = %+v", nv)
	}
	amd := vendorToolChecks(&preflight.GpuInfo{Vendor: "amd", Accel: "gfx1151"})
	if len(amd) != 2 || amd[0].Name != "amd-smi" || amd[1].Name != "rocminfo" {
		t.Fatalf("amd tools = %+v", amd)
	}
}

func TestABIFromVersion(t *testing.T) {
	cases := map[string]string{
		"Python 3.9.18":   "39",
		"Python 3.10.2":   "310",
		"Python 3.12.3":   "312",
		"no version here": "",
	}
	for in, want := range cases {
		if got := abiFromVersion(in); got != want {
			t.Errorf("abiFromVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReportHostPythonABIOverride(t *testing.T) {
	stubDoctor(t, intelSnapshot(), nil)
	report := ReportHostWithPython("test", "310")
	if !strings.HasPrefix(report.EnvKey, "xelp-ze-") || !strings.HasSuffix(report.EnvKey, "-py310") {
		t.Fatalf("env key = %q, want xelp-ze-*-py310", report.EnvKey)
	}
	if report.Checks == nil {
		t.Fatal("checks must be populated")
	}
	if report.Home == "" || report.FlashcliHome == "" {
		t.Fatalf("display anchors missing: home=%q flashcli_home=%q", report.Home, report.FlashcliHome)
	}
	if got := paths.Display(report.Home); got != "~" {
		t.Fatalf("user home display = %q, want ~", got)
	}
	if report.Version != "test" || report.OS == "" || report.Arch == "" {
		t.Fatalf("host summary missing: %+v", report)
	}
}

func TestReportHostSnapshotErrorAndWarning(t *testing.T) {
	stubDoctor(t, gpu.Snapshot{}, context.Canceled)
	report := ReportHost("test")
	if report.Details == nil || len(report.Details) != 1 || report.Details[0].OK || report.Details[0].Name != "gpu-snapshot" {
		t.Fatalf("snapshot failure detail = %+v", report.Details)
	}
	// Missing python is optional because the host provisions it on demand.
	oldPy := pythonDetailFn
	t.Cleanup(func() { pythonDetailFn = oldPy })
	pythonDetailFn = func() string { return "not found" }
	report = ReportHost("test")
	for _, c := range report.Checks {
		if c.Name == "python3" && (!c.Optional || strings.HasPrefix(c.Detail, "not found") == false) {
			t.Fatalf("missing python check = %+v", c)
		}
	}
	if len(report.Warnings) != 0 {
		t.Fatalf("missing auto-provisioned python must not warn: %v", report.Warnings)
	}
}

func TestAcceleratorDetailUnified(t *testing.T) {
	info := &preflight.GpuInfo{
		Vendor: "nvidia", GPUName: "NVIDIA GB10", SM: "121", RuntimeTag: "130", Unified: true,
	}
	if got := acceleratorDetail(info); got != "nvidia NVIDIA GB10 (CUDA 130, unified memory)" {
		t.Fatalf("detail = %q", got)
	}
	amd := &preflight.GpuInfo{Vendor: "amd", Accel: "gfx1151", RuntimeTag: "102", Unified: true}
	if got := acceleratorDetail(amd); got != "amd gfx1151 (ROCm 102, unified memory)" {
		t.Fatalf("amd detail = %q", got)
	}
	intel := &preflight.GpuInfo{Vendor: "intel", Accel: "xelp", GPUName: "Intel(R) UHD Graphics 730", RuntimeTag: "ze", Unified: true}
	if got := acceleratorDetail(intel); got != "intel Intel(R) UHD Graphics 730 (xelp, Level Zero, unified memory)" {
		t.Fatalf("intel detail = %q", got)
	}
	intel.Runtimes = []gpu.RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.3"}}
	if got := acceleratorDetail(intel); got != "intel Intel(R) UHD Graphics 730 (xelp, Level Zero, SYCL, unified memory)" {
		t.Fatalf("intel multi-runtime detail = %q", got)
	}
}

func TestIntelHostChecksSurfaceWarnings(t *testing.T) {
	stubDoctor(t, intelSnapshot(), nil)
	intelHostChecks = func(context.Context, []gpu.Device) []gpu.HostCheck {
		return []gpu.HostCheck{
			{Name: "wsl-gpu-bridge", OK: true, Detail: "/dev/dxg + libdxcore.so"},
			{Name: "level-zero", OK: true, Detail: "Level Zero initialized"},
			{Name: "sycl", OK: false, Detail: "SYCL runtime unavailable"},
		}
	}
	report := ReportHost("1.2.3")
	names := map[string]Check{}
	for _, c := range report.Checks {
		names[c.Name] = c
	}
	for _, name := range []string{"wsl-gpu-bridge", "level-zero", "sycl"} {
		if _, ok := names[name]; !ok {
			t.Fatalf("missing intel check %q: %v", name, report.Checks)
		}
	}
	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "sycl: SYCL runtime unavailable") {
		t.Fatalf("warnings = %v", report.Warnings)
	}
}

func TestReportCarriesUnifiedModelFields(t *testing.T) {
	info := preflight.GPUInfoFromDevices([]gpu.Device{{
		Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze", Accel: "xelp",
		RuntimeTag: "ze", UnifiedMemory: true, FormFactor: "integrated",
		MemoryTotal: 8 << 30, MemoryUsed: 1 << 30, MemoryFree: 7 << 30,
		DriverVersion: "32.0.101.7088",
		Runtimes:      []gpu.RuntimeCapability{{Name: "ze"}},
	}})
	if info == nil || info.Vendor != "intel" || info.Accel != "xelp" || info.RuntimeTag != "ze" || !info.Unified {
		t.Fatalf("intel info = %+v", info)
	}
	if len(info.Runtimes) != 1 || info.Runtimes[0].Name != "ze" {
		t.Fatalf("intel runtimes = %+v", info.Runtimes)
	}
}
