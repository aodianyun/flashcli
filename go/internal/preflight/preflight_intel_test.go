package preflight

import (
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/gpu"
)

func TestParseEnvKeyIntel(t *testing.T) {
	cases := []struct {
		key, accel, runtime string
	}{
		{"xelp-ze-windows-x86_64-py312", "xelp", "ze"},
		{"xelpg-ze-windows-x86_64-py312", "xelpg", "ze"},
		{"xe3-sycl-windows-x86_64-py312", "xe3", "sycl"},
		{"xe3-sycl20262-linux-x86_64-py312", "xe3", "sycl20262"},
	}
	for _, tc := range cases {
		k, err := ParseEnvKey(tc.key)
		if err != nil {
			t.Fatalf("%s: %v", tc.key, err)
		}
		if k.Vendor != "intel" || k.Accel != tc.accel || k.RuntimeTag != tc.runtime {
			t.Fatalf("%s parsed as %+v", tc.key, k)
		}
		if k.Name() != tc.key {
			t.Fatalf("%s roundtrip = %q", tc.key, k.Name())
		}
	}
}

func TestHostEnvKeyIntel(t *testing.T) {
	cases := []struct {
		vendor, accel, runtime, want string
	}{
		{"intel", "xelp", "ze", "xelp-ze-windows-x86_64-py312"},
		{"intel", "xelpg", "ze", "xelpg-ze-windows-x86_64-py312"},
		{"intel", "xe3", "sycl", "xe3-sycl-windows-x86_64-py312"},
	}
	for _, tc := range cases {
		if got := HostEnvKeyForAccel(tc.vendor, tc.accel, tc.runtime, "windows", "amd64", "312"); got != tc.want {
			t.Errorf("HostEnvKeyForAccel = %q want %q", got, tc.want)
		}
	}
	info := &GpuInfo{
		Vendor: "intel", Kind: "ze", Accel: "xelp", RuntimeTag: "ze",
		OSName: "windows", Arch: "x86_64", Unified: true,
		Runtimes: []RuntimeCapability{{Name: "ze"}},
	}
	if got := HostEnvKeyForInfo(info, "312"); got != "xelp-ze-windows-x86_64-py312" {
		t.Fatalf("intel host key = %q", got)
	}
	if got := VariantDirName(info, "312"); got != "xelp-ze-windows-x86_64-py312" {
		t.Fatalf("intel variant dir = %q", got)
	}
}

func TestHostEnvKeyForInfoTargetAndDeviceEnvKeys(t *testing.T) {
	info := &GpuInfo{
		Vendor: "intel", Kind: "ze", Accel: "xelp", RuntimeTag: "ze",
		OSName: "windows", Arch: "x86_64", Unified: true,
		Runtimes: []RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.2"}},
	}
	if got := HostEnvKeyForInfoTarget(info, "windows", "amd64", "312"); got != "xelp-ze-windows-x86_64-py312" {
		t.Fatalf("intel target key = %q", got)
	}
	if got := HostEnvKeyForInfoTarget(info, "linux", "amd64", "312"); got != "xelp-ze-linux-x86_64-py312" {
		t.Fatalf("intel linux target key = %q", got)
	}
	intelKeys := DeviceEnvKeys("intel", "xelp", "ze", "", "",
		[]RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.2"}}, "windows", "amd64", "312")
	if len(intelKeys) != 2 || intelKeys[0] != "xelp-ze-windows-x86_64-py312" || intelKeys[1] != "xelp-sycl-windows-x86_64-py312" {
		t.Fatalf("intel device keys = %v", intelKeys)
	}
	// A legacy device with only a runtime token still yields a candidate.
	fallbackKeys := DeviceEnvKeys("intel", "xelp", "sycl2026.2", "", "", nil, "windows", "amd64", "312")
	if len(fallbackKeys) != 1 || fallbackKeys[0] != "xelp-sycl-windows-x86_64-py312" {
		t.Fatalf("intel fallback device keys = %v", fallbackKeys)
	}
	amdKeys := DeviceEnvKeys("amd", "gfx1151", "102", "", "", nil, "linux", "amd64", "312")
	if len(amdKeys) != 1 || amdKeys[0] != "gfx1151-rocm102-linux-x86_64-py312" {
		t.Fatalf("amd device keys = %v", amdKeys)
	}
	amdCapKeys := DeviceEnvKeys("amd", "gfx1151", "", "", "",
		[]RuntimeCapability{{Name: "rocm", Version: "102"}}, "linux", "amd64", "312")
	if len(amdCapKeys) != 1 || amdCapKeys[0] != "gfx1151-rocm102-linux-x86_64-py312" {
		t.Fatalf("amd capability-only device keys = %v", amdCapKeys)
	}
	nvKeys := DeviceEnvKeys("nvidia", "89", "", "8.9", "130", nil, "linux", "amd64", "312")
	if len(nvKeys) != 1 || nvKeys[0] != "sm89-cu130-linux-x86_64-py312" {
		t.Fatalf("nvidia device keys = %v", nvKeys)
	}
	if got := DeviceEnvKeys("nvidia", "", "", "", "130", nil, "linux", "amd64", "312"); len(got) != 0 {
		t.Fatalf("nvidia missing compute capability keys = %v", got)
	}
}

func TestGPUInfoFromDevicesIntel(t *testing.T) {
	info := GPUInfoFromDevices([]gpu.Device{{
		Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
		Accel: "xelp", RuntimeTag: "ze", FormFactor: "integrated", UnifiedMemory: true,
		DriverVersion: "32.0.101.7088",
		Runtimes:      []gpu.RuntimeCapability{{Name: "ze"}},
	}})
	if info == nil || info.Vendor != "intel" || info.Kind != "ze" || info.Accel != "xelp" ||
		info.RuntimeTag != "ze" || info.Driver != "32.0.101.7088" || !info.Unified {
		t.Fatalf("intel info = %+v", info)
	}
	if len(info.Runtimes) != 1 || info.Runtimes[0].Name != "ze" {
		t.Fatalf("intel runtimes = %+v", info.Runtimes)
	}
	if got := TorchIndexForRuntime("intel", "ze"); got != "xpu" {
		t.Fatalf("intel torch index = %q", got)
	}
	if info.TorchIndex != "xpu" {
		t.Fatalf("intel info torch index = %q", info.TorchIndex)
	}
}

func TestGPUInfoFromDevicesWSLIntelRuntimes(t *testing.T) {
	info := GPUInfoFromDevices([]gpu.Device{{
		Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
		Accel: "xelp", RuntimeTag: "ze", FormFactor: "integrated", UnifiedMemory: true,
		DriverVersion: "32.0.101.7088",
		Runtimes:      []RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.3.1"}},
	}})
	if info == nil || info.Vendor != "intel" || info.Accel != "xelp" || info.RuntimeTag != "ze" {
		t.Fatalf("wsl intel info = %+v", info)
	}
	if len(info.Runtimes) != 2 || info.Runtimes[0].Name != "ze" || info.Runtimes[1].Name != "sycl" ||
		info.Runtimes[1].Version != "2026.3.1" {
		t.Fatalf("wsl intel runtimes = %+v", info.Runtimes)
	}
	if got := HostEnvKeyForInfoTarget(info, "linux", "amd64", "312"); got != "xelp-ze-linux-x86_64-py312" {
		t.Fatalf("wsl intel host key = %q", got)
	}
	keys := DeviceEnvKeys("intel", "xelp", "ze", "", "", info.Runtimes, "linux", "amd64", "312")
	if len(keys) != 2 || keys[0] != "xelp-ze-linux-x86_64-py312" || keys[1] != "xelp-sycl-linux-x86_64-py312" {
		t.Fatalf("wsl intel device keys = %v", keys)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		have, want string
		wantCmp    int
		wantOK     bool
	}{
		{"2026.2", "2026.2", 0, true},
		{"20262", "2026.2", 0, true},
		{"2026.2", "20262", 0, true},
		{"2026", "2026.2", -1, true},
		{"2026.10", "2026.2", 1, true},
		{"2027.1", "2026.2", 1, true},
		{"1.6", "1.0", 1, true},
		{"", "1", 0, false},
		{"abc", "1", 0, false},
	}
	for _, tc := range cases {
		got, ok := compareVersions(tc.have, tc.want)
		if ok != tc.wantOK || (ok && got != tc.wantCmp) {
			t.Errorf("compareVersions(%q,%q) = %d,%v want %d,%v", tc.have, tc.want, got, ok, tc.wantCmp, tc.wantOK)
		}
	}
}

func TestMatchRuntimeVersionTokenAndFamilyScopedMin(t *testing.T) {
	host, _ := ParseEnvKey("xelp-ze-windows-x86_64-py312")
	host.Runtimes = []RuntimeCapability{{Name: "ze", Version: "1.6"}, {Name: "sycl", Version: "2025.1"}}
	if !matchHost(map[string]any{
		"vendor": "intel", "runtime": "sycl2025.1",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("versioned sycl runtime token should match host capability")
	}
	if matchHost(map[string]any{
		"vendor": "intel", "runtime": "sycl20262",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("newer sycl version token must not match older host")
	}
	// runtime_min must be evaluated against the requested runtime family; a
	// different runtime with a large version number must not leak into it.
	host.Runtimes = []RuntimeCapability{{Name: "ze", Version: "1.6"}, {Name: "sycl", Version: "2025.1"}}
	if matchHost(map[string]any{
		"vendor": "intel", "runtime": "sycl", "runtime_min": "2026.2",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("runtime_min leaked across runtime families")
	}
	host.Runtimes = []RuntimeCapability{{Name: "ze", Version: "2027.1"}, {Name: "sycl", Version: "2025.1"}}
	if matchHost(map[string]any{
		"vendor": "intel", "runtime": "sycl", "runtime_min": "2026.2",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("unrelated high ze version satisfied sycl runtime_min")
	}
	if !matchHost(map[string]any{
		"vendor": "intel", "runtime": "ze", "runtime_min": "2027.1",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("matching ze runtime_min should pass")
	}
}

func TestMatchIntelRuntimeAndCapabilities(t *testing.T) {
	host, _ := ParseEnvKey("xelp-ze-windows-x86_64-py312")
	host.Runtimes = []RuntimeCapability{{Name: "ze", Version: "1.6"}, {Name: "sycl", Version: "2026.2"}}
	if !matchHost(map[string]any{
		"vendor": "intel", "accel": []any{"xelp", "xelpg"}, "runtime": "ze",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("intel explicit compatibility match should succeed")
	}
	if !matchHost(map[string]any{
		"vendor": "intel", "runtime": "sycl", "runtime_min": "2026.2",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("sycl capability match should succeed")
	}
	if matchHost(map[string]any{
		"vendor": "intel", "runtime": "sycl", "runtime_min": "2027.1",
		"os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("runtime_min newer than host must not match")
	}
	if matchHost(map[string]any{
		"vendor": "nvidia", "os": "windows", "arch": "x86_64", "python_abi": "312",
	}, host) {
		t.Fatal("vendor mismatch must not match")
	}
	// Broad OS/ABI fallback remains allowed for unadapted platforms.
	if !matchHost(map[string]any{"os": "windows", "arch": "x86_64", "python_abi": "312"}, host) {
		t.Fatal("broad OS/ABI fallback must remain allowed")
	}
}

func TestResolveEnvironmentIntelExplicitCompatibility(t *testing.T) {
	keys := []string{"xelpg-ze-windows-x86_64-py312", "xelp-ze-windows-x86_64-py312"}
	matches := map[string]map[string]any{
		"xelpg-ze-windows-x86_64-py312": {
			"vendor": "intel", "accel": []any{"xelp", "xelpg"}, "runtime": "ze",
			"os": "windows", "arch": "x86_64", "python_abi": "312",
		},
	}
	host, _ := ParseEnvKey("xelp-ze-windows-x86_64-py312")
	got, err := ResolveEnvironment(keys, matches, host, "")
	if err != nil || got != "xelp-ze-windows-x86_64-py312" {
		t.Fatalf("exact Intel key = %q, %v", got, err)
	}
	onlyXelpg := []string{"xelpg-ze-windows-x86_64-py312"}
	got, err = ResolveEnvironment(onlyXelpg, matches, host, "")
	if err != nil || got != "xelpg-ze-windows-x86_64-py312" {
		t.Fatalf("cross-arch Intel fallback = %q, %v", got, err)
	}
	// Pure OS/ABI fallback still selects the only environment for an
	// unadapted host key.
	broad := map[string]map[string]any{
		"xelpg-ze-windows-x86_64-py312": {"os": "windows", "arch": "x86_64", "python_abi": "312"},
	}
	unadapted, _ := ParseEnvKey("cpu-windows-x86_64-py312")
	got, err = ResolveEnvironment(onlyXelpg, broad, unadapted, "")
	if err != nil || got != "xelpg-ze-windows-x86_64-py312" {
		t.Fatalf("broad fallback = %q, %v", got, err)
	}
}

func TestResolveEnvironmentLooseUsesIntelRuntimeCapabilities(t *testing.T) {
	// A host with both ze and sycl capabilities can run a sycl-only cell even
	// though the rendered host key uses the primary ze token.
	host, _ := ParseEnvKey("xelp-ze-windows-x86_64-py312")
	host.Runtimes = []RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.2"}}
	keys := []string{"xelp-sycl-windows-x86_64-py312"}
	got, err := ResolveEnvironment(keys, nil, host, "")
	if err != nil || got != keys[0] {
		t.Fatalf("secondary Intel runtime resolution = %q, %v", got, err)
	}
	// Versioned cells match the detected capability version, not the
	// unversioned host-key token.
	versionedHost, _ := ParseEnvKey("xe3-sycl-windows-x86_64-py312")
	versionedHost.Runtimes = []RuntimeCapability{{Name: "sycl", Version: "2026.2"}}
	versioned := []string{"xe3-sycl20262-windows-x86_64-py312"}
	got, err = ResolveEnvironment(versioned, nil, versionedHost, "")
	if err != nil || got != versioned[0] {
		t.Fatalf("versioned Intel runtime resolution = %q, %v", got, err)
	}
	// An Intel GPU without any initialized runtime must not select a runtime
	// cell from hardware presence alone.
	noRuntime, _ := ParseEnvKey("xelp-windows-x86_64-py312")
	if _, err := ResolveEnvironment([]string{"xelp-ze-windows-x86_64-py312"}, nil, noRuntime, ""); err == nil || !strings.Contains(err.Error(), "Intel runtime") {
		t.Fatalf("no-runtime Intel host error = %v", err)
	}
}

func TestIntelRuntimeCompatibility(t *testing.T) {
	if runtimeCompatibleFor("intel", "ze", "sycl") {
		t.Fatal("ze cell must not load on sycl-only runtime tag")
	}
	if !runtimeCompatibleFor("intel", "ze", "ze") {
		t.Fatal("ze cell should load on ze host")
	}
	if runtimeCompatibleFor("intel", "sycl2027.1", "sycl2026.2") {
		t.Fatal("newer sycl cell must not load on older host")
	}
	if !runtimeCompatibleFor("intel", "sycl2026.2", "sycl20262") {
		t.Fatal("dotted and compact sycl versions should compare")
	}
	// Loose resolution must not cross Intel runtime families.
	host, _ := ParseEnvKey("xelp-sycl-windows-x86_64-py312")
	if _, err := ResolveEnvironment([]string{"xelp-ze-windows-x86_64-py312"}, nil, host, ""); err == nil || !strings.Contains(err.Error(), "Intel runtime") {
		t.Fatalf("cross-runtime loose match error = %v", err)
	}
}
