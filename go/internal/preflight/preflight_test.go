package preflight

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/gpu"
)

func TestParseEnvKey(t *testing.T) {
	k, err := ParseEnvKey("sm89-cu124-linux-x86_64-py312")
	if err != nil {
		t.Fatal(err)
	}
	if k.SM != "89" || k.CudaTag != "124" || k.OSName != "linux" || k.Arch != "x86_64" || k.PythonMinor != "312" {
		t.Fatalf("unexpected: %+v", k)
	}
	if k.Name() != "sm89-cu124-linux-x86_64-py312" {
		t.Fatalf("roundtrip = %q", k.Name())
	}
	if _, err := ParseEnvKey("bad"); err == nil {
		t.Fatal("expected error")
	}
}

func TestVariantDirName(t *testing.T) {
	gpu := &GpuInfo{SM: "120", CudaTag: "130", OSName: "linux", Arch: "x86_64"}
	if got := VariantDirName(gpu, "310"); got != "sm120-cu130-linux-x86_64-py310" {
		t.Fatalf("VariantDirName = %q", got)
	}
}

func TestHostEnvKeyForOS(t *testing.T) {
	if got := HostEnvKeyForOS("89", "130", "Linux", "amd64", ""); got != "sm89-cu130-linux-x86_64" {
		t.Fatalf("gpu key = %q", got)
	}
	if got := HostEnvKeyForOS("", "", "linux", "arm64", "312"); got != "cpu-linux-aarch64-py312" {
		t.Fatalf("cpu key = %q", got)
	}
}

func TestScoreEnvKeyMatch(t *testing.T) {
	host, _ := ParseEnvKey("sm89-cu124-linux-x86_64-py312")
	exact, _ := ParseEnvKey("sm89-cu124-linux-x86_64-py312")
	if ScoreEnvKeyMatch(exact, host) != 35 {
		t.Fatalf("exact score = %d", ScoreEnvKeyMatch(exact, host))
	}
	wrongPy, _ := ParseEnvKey("sm89-cu124-linux-x86_64-py310")
	if ScoreEnvKeyMatch(wrongPy, host) != 0 {
		t.Fatal("python mismatch should score 0")
	}
	sameFamily, _ := ParseEnvKey("sm89-cu128-linux-x86_64-py312")
	if s := ScoreEnvKeyMatch(sameFamily, host); s <= 20 {
		t.Fatalf("same-family score = %d", s)
	}
}

func TestResolveRuntimeEnvKey(t *testing.T) {
	runtimeMap := map[string]string{
		"sm89-cu124-linux-x86_64-py312":  "runtime/sm89-cu124-linux-x86_64-py312",
		"sm120-cu130-linux-x86_64-py312": "runtime/sm120-cu130-linux-x86_64-py312",
	}
	if got := ResolveRuntimeEnvKey(runtimeMap, "sm89-cu124-linux-x86_64-py312"); got != "sm89-cu124-linux-x86_64-py312" {
		t.Fatalf("exact = %q", got)
	}
	// sm89 host with only a cu128 artifact of the same family.
	family := map[string]string{"sm89-cu128-linux-x86_64-py312": "runtime/x"}
	if got := ResolveRuntimeEnvKey(family, "sm89-cu124-linux-x86_64-py312"); got != "sm89-cu128-linux-x86_64-py312" {
		t.Fatalf("fuzzy = %q", got)
	}
	// python mismatch -> no match.
	if got := ResolveRuntimeEnvKey(map[string]string{"sm89-cu124-linux-x86_64-py310": "x"}, "sm89-cu124-linux-x86_64-py312"); got != "" {
		t.Fatalf("expected no match, got %q", got)
	}
}

func TestResolveRuntimeEnvKeyOverride(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "sm120-cu130-linux-x86_64-py312")
	rm := map[string]string{
		"sm89-cu124-linux-x86_64-py312":  "a",
		"sm120-cu130-linux-x86_64-py312": "b",
	}
	if got := ResolveRuntimeEnvKey(rm, "sm89-cu124-linux-x86_64-py312"); got != "sm120-cu130-linux-x86_64-py312" {
		t.Fatalf("override = %q", got)
	}
}

func TestResolveRuntimeEnvKeyRejectsUndeclaredOverride(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "missing")
	rm := map[string]string{"sm89-cu124-linux-x86_64-py312": "a"}
	if got, err := ResolveRuntimeEnvKeyChecked(rm, "sm89-cu124-linux-x86_64-py312"); err == nil || got != "" {
		t.Fatalf("checked override = %q, %v; want undeclared override error", got, err)
	}
}

func TestTorchIndexForTag(t *testing.T) {
	if TorchIndexForTag("130") != "cu128" || TorchIndexForTag("128") != "cu128" || TorchIndexForTag("124") != "cu124" {
		t.Fatal("torch index mapping wrong")
	}
}

func TestHostEnvKeyCPU(t *testing.T) {
	cases := []struct {
		goos, goarch, want string
	}{
		{"linux", "amd64", "cpu-linux-x86_64-py312"},
		{"windows", "amd64", "cpu-windows-x86_64-py312"},
		{"linux", "arm64", "cpu-linux-aarch64-py312"},
	}
	for _, tc := range cases {
		if got := HostEnvKeyForOS("", "", tc.goos, tc.goarch, "312"); got != tc.want {
			t.Fatalf("CPU host key for %s/%s = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
}

func TestResolveEnvironmentFallback(t *testing.T) {
	keys := []string{"nvidia-linux", "linux", "cpu-linux"}
	matches := map[string]map[string]any{
		"nvidia-linux": {"os": "linux", "arch": "x86_64", "python_abi": "312", "vendor": "nvidia"},
		"linux":        {"os": "linux", "arch": "x86_64", "python_abi": "312"},
		"cpu-linux":    {"os": "linux", "arch": "x86_64", "python_abi": "312", "vendor": "cpu"},
	}
	host, _ := ParseEnvKey("sm120-cu130-linux-x86_64-py312")
	got, err := ResolveEnvironment(keys, matches, host, "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "nvidia-linux" {
		t.Fatalf("resolved = %q", got)
	}
	cpu, _ := ParseEnvKey("cpu-linux-x86_64-py312")
	got, err = ResolveEnvironment(keys, matches, cpu, "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "cpu-linux" {
		t.Fatalf("CPU resolved = %q", got)
	}
}

func TestResolveEnvironmentWithDefault(t *testing.T) {
	host, _ := ParseEnvKey("sm86-cu128-linux-x86_64-py312")
	keys := []string{"exact", "specific", "older", "newer", "default", "exact-host"}
	keys = append(keys, "sm86-cu128-linux-x86_64-py312")
	matches := map[string]map[string]any{
		"specific": {
			"os": "linux", "arch": "x86_64", "python_abi": "312",
			"vendor": "nvidia", "sm": "86", "cuda": "128",
		},
	}
	cases := []struct {
		name     string
		keys     []string
		matches  map[string]map[string]any
		host     EnvKey
		override string
		want     string
		wantErr  string
	}{
		{name: "exact beats default", keys: keys, matches: matches, host: host, want: "sm86-cu128-linux-x86_64-py312"},
		{name: "explicit match beats default", keys: []string{"specific", "default"}, matches: matches, host: host, want: "specific"},
		{
			name: "loose compatible cell beats default",
			keys: []string{"sm86-cu124-linux-x86_64-py312", "default"},
			host: host,
			want: "sm86-cu124-linux-x86_64-py312",
		},
		{name: "no match uses default", keys: []string{"windows", "default"}, host: host, want: "default"},
		{
			name: "newer runtime unavailable uses default",
			keys: []string{"sm86-cu130-linux-x86_64-py312", "default"},
			host: host,
			want: "default",
		},
		{name: "invalid override does not fall back", keys: []string{"default"}, host: host, override: "missing", wantErr: "not declared"},
		{
			name: "ambiguous explicit match does not fall back",
			keys: []string{"a", "b", "default"},
			matches: map[string]map[string]any{
				"a": {"os": "linux", "arch": "x86_64", "python_abi": "312"},
				"b": {"os": "linux", "arch": "x86_64", "python_abi": "312"},
			},
			host:    host,
			wantErr: "ambiguous fallback",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveEnvironmentWithDefault(tc.keys, tc.matches, tc.host, tc.override, "default")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want contains %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("resolved = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestResolveEnvironmentTable(t *testing.T) {
	host := EnvKey{
		PlatformTail: "sm120-cu130", OSName: "linux", Arch: "x86_64",
		PythonMinor: "312", SM: "120", CudaTag: "130",
	}
	cases := []struct {
		name     string
		keys     []string
		matches  map[string]map[string]any
		host     EnvKey
		override string
		want     string
		wantErr  string
	}{
		{
			name: "exact key beats more specific fallback",
			keys: []string{"sm120-cu130-linux-x86_64-py312", "nvidia-extra"},
			matches: map[string]map[string]any{
				"nvidia-extra": {
					"os": "linux", "arch": "x86_64", "python_abi": "312",
					"vendor": "nvidia", "sm": "120", "cuda": "130",
				},
			},
			host: host,
			want: "sm120-cu130-linux-x86_64-py312",
		},
		{
			name: "lists and aliases match",
			keys: []string{"windows-arm"},
			matches: map[string]map[string]any{
				"windows-arm": {
					"os": []any{"windows", "win32"}, "arch": []any{"arm64"},
					"python_abi": "312", "vendor": []any{"nvidia", "amd"},
				},
			},
			host: EnvKey{PlatformTail: "sm120-cu130", OSName: "win32", Arch: "aarch64", PythonMinor: "312"},
			want: "windows-arm",
		},
		{
			name: "sm and cuda dimensions",
			keys: []string{"nvidia-sm120-cu130"},
			matches: map[string]map[string]any{
				"nvidia-sm120-cu130": {
					"os": "linux", "arch": "x86_64", "python_abi": "312",
					"vendor": "nvidia", "sm": "120", "cuda": []any{"130"},
				},
			},
			host: host,
			want: "nvidia-sm120-cu130",
		},
		{
			name: "py prefix normalization",
			keys: []string{"cpu"},
			matches: map[string]map[string]any{
				"cpu": {"os": "linux", "arch": "x86_64", "python_abi": "py312", "vendor": "cpu"},
			},
			host: EnvKey{PlatformTail: "cpu", OSName: "linux", Arch: "x86_64", PythonMinor: "312"},
			want: "cpu",
		},
		{
			name:     "invalid override",
			keys:     []string{"cpu"},
			override: "nope",
			host:     host,
			wantErr:  "not declared",
		},
		{
			name:     "override exact key",
			keys:     []string{"cpu", "nvidia"},
			override: "cpu",
			host:     host,
			want:     "cpu",
		},
		{
			name: "a runtime for a newer CUDA than the driver is rejected",
			keys: []string{"sm86-cu130-linux-x86_64-py312"},
			host: EnvKey{
				PlatformTail: "sm86-cu128", OSName: "linux", Arch: "x86_64",
				PythonMinor: "312", SM: "86", CudaTag: "128",
			},
			wantErr: "newer NVIDIA driver",
		},
		{
			name: "an older CUDA cell runs on a newer driver",
			keys: []string{"sm86-cu124-linux-x86_64-py312"},
			host: EnvKey{
				PlatformTail: "sm86-cu128", OSName: "linux", Arch: "x86_64",
				PythonMinor: "312", SM: "86", CudaTag: "128",
			},
			want: "sm86-cu124-linux-x86_64-py312",
		},
		{
			name: "a different SM is never a loose match",
			keys: []string{"sm89-cu130-linux-x86_64-py312"},
			host: EnvKey{
				PlatformTail: "sm86-cu130", OSName: "linux", Arch: "x86_64",
				PythonMinor: "312", SM: "86", CudaTag: "130",
			},
			wantErr: "no environment matches",
		},
		{
			name: "same CUDA family wins over a newer major",
			keys: []string{"sm86-cu124-linux-x86_64-py312", "sm86-cu130-linux-x86_64-py312"},
			host: EnvKey{
				PlatformTail: "sm86-cu128", OSName: "linux", Arch: "x86_64",
				PythonMinor: "312", SM: "86", CudaTag: "128",
			},
			want: "sm86-cu124-linux-x86_64-py312",
		},
		{
			name: "no match",
			keys: []string{"windows"},
			matches: map[string]map[string]any{
				"windows": {"os": "windows", "arch": "x86_64", "python_abi": "312"},
			},
			host:    host,
			wantErr: "no environment matches",
		},
		{
			name: "same specificity tie",
			keys: []string{"a", "b"},
			matches: map[string]map[string]any{
				"a": {"os": "linux", "arch": "x86_64", "python_abi": "312", "vendor": "nvidia"},
				"b": {"os": "linux", "arch": "x86_64", "python_abi": "312", "vendor": []any{"nvidia"}},
			},
			host:    host,
			wantErr: "ambiguous fallback",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveEnvironment(tc.keys, tc.matches, tc.host, tc.override)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want contains %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetectGPUWSLFallback(t *testing.T) {
	if _, err := os.Stat("/usr/lib/wsl/lib/nvidia-smi"); err != nil {
		return // not a WSL host, nothing to assert
	}
	t.Setenv("PATH", t.TempDir())
	gpu := DetectGPU()
	if gpu == nil {
		t.Fatal("DetectGPU should use the WSL nvidia-smi fallback")
	}
	if gpu.SM == "" || gpu.CudaTag == "" {
		t.Fatalf("incomplete GPU info: %+v", gpu)
	}
}

func TestParseEnvKeyAMD(t *testing.T) {
	k, err := ParseEnvKey("gfx1151-rocm102-linux-x86_64-py312")
	if err != nil {
		t.Fatal(err)
	}
	if k.Vendor != "amd" || k.Accel != "gfx1151" || k.RuntimeTag != "102" {
		t.Fatalf("identity = %+v", k)
	}
	if k.SM != "" || k.CudaTag != "" {
		t.Fatalf("NVIDIA fields should stay empty: %+v", k)
	}
	if k.Name() != "gfx1151-rocm102-linux-x86_64-py312" {
		t.Fatalf("roundtrip = %q", k.Name())
	}
}

func TestParseEnvKeyIluvatar(t *testing.T) {
	k, err := ParseEnvKey("ivcore11-corex44-linux-x86_64-py311")
	if err != nil {
		t.Fatal(err)
	}
	if k.Vendor != "iluvatar" || k.Accel != "ivcore11" || k.RuntimeTag != "44" {
		t.Fatalf("identity = %+v", k)
	}
}

func TestHostEnvKeyForAccel(t *testing.T) {
	cases := []struct {
		vendor, accel, runtime string
		want                   string
	}{
		{"nvidia", "120", "130", "sm120-cu130-linux-x86_64-py312"},
		{"amd", "gfx1151", "102", "gfx1151-rocm102-linux-x86_64-py312"},
		{"amd", "gfx942", "63", "gfx942-rocm63-linux-x86_64-py312"},
		{"cpu", "", "", "cpu-linux-x86_64-py312"},
	}
	for _, tc := range cases {
		if got := HostEnvKeyForAccel(tc.vendor, tc.accel, tc.runtime, "linux", "amd64", "312"); got != tc.want {
			t.Errorf("HostEnvKeyForAccel(%q,%q,%q) = %q, want %q", tc.vendor, tc.accel, tc.runtime, got, tc.want)
		}
	}
}

func TestHostEnvKeyForInfoAMD(t *testing.T) {
	info := &GpuInfo{
		Vendor: "amd", Kind: "rocm", Accel: "gfx1151", RuntimeTag: "102",
		OSName: "linux", Arch: "x86_64",
	}
	if got := HostEnvKeyForInfo(info, "312"); got != "gfx1151-rocm102-linux-x86_64-py312" {
		t.Fatalf("amd host key = %q", got)
	}
}

func TestResolveEnvironmentAMD(t *testing.T) {
	host, _ := ParseEnvKey("gfx1151-rocm102-linux-x86_64-py312")
	keys := []string{"gfx1151-rocm102-linux-x86_64-py312"}
	if got, err := ResolveEnvironment(keys, nil, host, ""); err != nil || got != keys[0] {
		t.Fatalf("exact amd = %q, %v", got, err)
	}

	wrongGFX := []string{"gfx942-rocm102-linux-x86_64-py312"}
	if _, err := ResolveEnvironment(wrongGFX, nil, host, ""); err == nil {
		t.Fatal("wrong gfx must not match")
	}

	// A CPU host must not loose-match an accelerator cell.
	cpu, _ := ParseEnvKey("cpu-linux-x86_64-py312")
	if _, err := ResolveEnvironment(keys, nil, cpu, ""); err == nil {
		t.Fatal("cpu host must not select a gfx cell")
	}

	// Legacy bundles used match.vendor=cpu as a workaround; keep it working.
	legacy := map[string]map[string]any{
		keys[0]: {"os": "linux", "arch": "x86_64", "python_abi": "312", "vendor": "cpu"},
	}
	if got, err := ResolveEnvironment(keys, legacy, cpu, ""); err != nil || got != keys[0] {
		t.Fatalf("legacy cpu match = %q, %v", got, err)
	}

	// A newer ROCm cell is rejected, while an older one runs on a newer runtime.
	older, _ := ParseEnvKey("gfx1151-rocm63-linux-x86_64-py312")
	newer := []string{"gfx1151-rocm102-linux-x86_64-py312"}
	if _, err := ResolveEnvironment(newer, nil, older, ""); err == nil || !strings.Contains(err.Error(), "newer ROCm runtime") {
		t.Fatalf("newer ROCm error = %v", err)
	}
	if got, err := ResolveEnvironment([]string{"gfx1151-rocm63-linux-x86_64-py312"}, nil, host, ""); err != nil || got != "gfx1151-rocm63-linux-x86_64-py312" {
		t.Fatalf("older ROCm cell = %q, %v", got, err)
	}
}

func TestMatchGFXAndROCM(t *testing.T) {
	host, _ := ParseEnvKey("gfx1151-rocm102-linux-x86_64-py312")
	ok := map[string]any{
		"os": "linux", "arch": "x86_64", "python_abi": "312",
		"vendor": "amd", "gfx": "gfx1151", "rocm": "102",
	}
	if !matchHost(ok, host) {
		t.Fatal("gfx/rocm match should succeed")
	}
	bad := map[string]any{
		"os": "linux", "arch": "x86_64", "python_abi": "312",
		"vendor": "amd", "gfx": "gfx942", "rocm": "102",
	}
	if matchHost(bad, host) {
		t.Fatal("wrong gfx must not match")
	}
}

func TestTorchIndexForRuntime(t *testing.T) {
	cases := []struct{ vendor, tag, want string }{
		{"nvidia", "130", "cu128"},
		{"nvidia", "124", "cu124"},
		{"amd", "102", "rocm10.2"},
		{"amd", "63", "rocm6.3"},
		{"amd", "72", "rocm7.2"},
	}
	for _, tc := range cases {
		if got := TorchIndexForRuntime(tc.vendor, tc.tag); got != tc.want {
			t.Errorf("TorchIndexForRuntime(%q,%q) = %q, want %q", tc.vendor, tc.tag, got, tc.want)
		}
	}
}

func TestGPUInfoFromDevices(t *testing.T) {
	t.Setenv("FLASHCLI_CUDA_TAG", "")
	if got := GPUInfoFromDevices(nil); got != nil {
		t.Fatalf("empty inventory info = %+v, want nil", got)
	}

	info := GPUInfoFromDevices([]gpu.Device{{
		Vendor: "nvidia", Kind: "cuda", Name: "NVIDIA Test GPU", Accel: "120",
		RuntimeTag: "130", CUDARaw: "13.1", DriverVersion: "999.1",
	}})
	if info == nil || info.Vendor != "nvidia" || info.SM != "120" ||
		info.CudaTag != "130" || info.CUDARaw != "13.1" ||
		info.TorchIndex != "cu128" || info.Driver != "999.1" ||
		info.GPUName != "NVIDIA Test GPU" {
		t.Fatalf("nvidia info = %+v", info)
	}

	// Without an NVML tag the raw CUDA version is mapped to the tag.
	info = GPUInfoFromDevices([]gpu.Device{{
		Vendor: "nvidia", Kind: "cuda", Name: "RAW GPU", CUDARaw: "13.0",
	}})
	if info == nil || info.CudaTag != "130" || info.CUDARaw != "13.0" {
		t.Fatalf("raw info = %+v", info)
	}

	// Tag override still wins, and ComputeCap is the fallback SM source.
	t.Setenv("FLASHCLI_CUDA_TAG", "cu124")
	info = GPUInfoFromDevices([]gpu.Device{{
		Vendor: "nvidia", Kind: "cuda", Name: "Fallback GPU", ComputeCap: "12.0",
	}})
	if info == nil || info.SM != "120" || info.CudaTag != "124" || info.CUDARaw != "" {
		t.Fatalf("override info = %+v", info)
	}

	info = GPUInfoFromDevices([]gpu.Device{{
		Vendor: "amd", Kind: "rocm", Name: "Radeon", Accel: "gfx1151",
		RuntimeTag: "102", DriverVersion: "6.0", UnifiedMemory: true,
	}})
	if info == nil || info.Vendor != "amd" || info.Kind != "rocm" ||
		info.Accel != "gfx1151" || info.RuntimeTag != "102" ||
		info.Driver != "6.0" || info.GPUName != "Radeon" || !info.Unified {
		t.Fatalf("amd info = %+v", info)
	}
}

func TestGPUInfoUnifiedSoCEnvKey(t *testing.T) {
	t.Setenv("FLASHCLI_CUDA_TAG", "")
	ctx := context.Background()
	// A unified-memory NVIDIA SoC (GB10-class) reports no dedicated memory but
	// still exposes compute capability and the driver CUDA version.
	devices, err := gpu.Parse("0, NVIDIA GB10, [N/A], [N/A], [N/A], N/A, N/A, 45, 12.3, [N/A], [N/A], 1200, 950, 580.1, On, Default, 12.1, GPU-abc\n")
	if err != nil {
		t.Fatal(err)
	}
	devices[0].CUDARaw = "13.0"
	info := gpuInfoFromDevices(ctx, devices)
	if info == nil || info.Vendor != "nvidia" || info.SM != "121" ||
		info.CudaTag != "130" || !info.Unified || info.GPUName != "NVIDIA GB10" {
		t.Fatalf("unified info = %+v", info)
	}
	if got := HostEnvKeyForInfo(&GpuInfo{
		Vendor: "nvidia", SM: "121", CudaTag: "130", OSName: "linux", Arch: "aarch64", Unified: true,
	}, "312"); got != "sm121-cu130-linux-aarch64-py312" {
		t.Fatalf("unified env key = %q", got)
	}
}

func TestRuntimeCudaTagFromCanonicalEnvKeys(t *testing.T) {
	for key, want := range map[string]string{
		"sm120-cu130-linux-x86_64-py312":     "130",
		"gfx1151-rocm102-linux-x86_64-py312": "",
		"cpu-windows-x86_64-py312":           "",
		"xelpg-ze-windows-x86_64-py312":      "",
	} {
		if got := RuntimeCudaTag(key); got != want {
			t.Errorf("RuntimeCudaTag(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestRuntimeCudaTagForSymbolicFallbackMetadata(t *testing.T) {
	nvidiaMatch := map[string]any{
		"vendor":     "nvidia",
		"cuda":       []any{"130"},
		"os":         "linux",
		"arch":       "x86_64",
		"python_abi": "312",
	}
	for _, key := range []string{
		"shared-nvidia",
		"shared-nvidia-linux-x86_64",
		"nvidia-sm120-cu130",
	} {
		if got := RuntimeCudaTagFor(key, nvidiaMatch); got != "130" {
			t.Errorf("RuntimeCudaTagFor(%q, nvidia match) = %q, want 130", key, got)
		}
	}
	cpuMatch := map[string]any{
		"vendor":     "cpu",
		"os":         "linux",
		"arch":       "x86_64",
		"python_abi": "312",
	}
	for _, key := range []string{"shared-cpu", "shared-cpu-linux-x86_64"} {
		if got := RuntimeCudaTagFor(key, cpuMatch); got != "" {
			t.Errorf("RuntimeCudaTagFor(%q, cpu match) = %q, want empty", key, got)
		}
	}
}
