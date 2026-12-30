package gpu

import (
	"encoding/binary"
	"strings"
	"testing"
)

func TestParseWSLDXCoreDriverVersion(t *testing.T) {
	// libdxcore.so stores 32.0.101.7088 as revision, build, minor, major.
	raw := []byte{0xb0, 0x1b, 0x65, 0x00, 0x00, 0x00, 0x20, 0x00}
	if got := parseWSLDXCoreDriverVersion(raw); got != "32.0.101.7088" {
		t.Fatalf("driver version = %q, want 32.0.101.7088", got)
	}
	if got := parseWSLDXCoreDriverVersion(raw[:4]); got != "" {
		t.Fatalf("short driver version = %q, want empty", got)
	}
}

func TestDecodeWSLDXCoreString(t *testing.T) {
	ansi := append([]byte("Intel(R) UHD Graphics 730"), 0)
	if got := decodeWSLDXCoreString(ansi); got != "Intel(R) UHD Graphics 730" {
		t.Fatalf("ansi description = %q", got)
	}
	utf16 := []byte{0x49, 0, 0x6e, 0, 0x74, 0, 0x65, 0, 0x6c, 0, 0, 0}
	if got := decodeWSLDXCoreString(utf16); got != "Intel" {
		t.Fatalf("utf16 description = %q", got)
	}
	if got := decodeWSLDXCoreString(nil); got != "" {
		t.Fatalf("nil description = %q", got)
	}
}

func TestReorderWSLIntelAdaptersByLevelZero(t *testing.T) {
	adapters := []wslIntelAdapter{
		{Name: "first", VendorID: 0x8086, DeviceID: 0x4682},
		{Name: "second", VendorID: 0x8086, DeviceID: 0x56A0},
	}
	ordered := reorderWSLIntelAdapters(adapters, []zeDeviceIdentity{
		{Type: 1, VendorID: 0x8086, DeviceID: 0x56A0},
	})
	if len(ordered) != 2 || ordered[0].Name != "second" || ordered[1].Name != "first" {
		t.Fatalf("ordered adapters = %+v", ordered)
	}
	if len(adapters) != 2 || adapters[0].Name != "first" {
		t.Fatal("reorder must not mutate input")
	}
	if got := reorderWSLIntelAdapters(adapters, nil); len(got) != 2 || got[0].Name != "first" {
		t.Fatalf("unchanged order = %+v", got)
	}
}

func TestBuildWSLIntelDevicesMemoryAndRuntimes(t *testing.T) {
	adapters := []wslIntelAdapter{{
		Name:                 "Intel(R) UHD Graphics 730",
		VendorID:             0x8086,
		DeviceID:             0x4682,
		SharedSystemMemory:   8 << 30,
		DedicatedVideoMemory: 128 << 20,
		Integrated:           true,
		IsHardware:           true,
		DriverVersion:        "32.0.101.7088",
		SharedUsage:          1 << 30,
	}, {
		Name:                 "Intel(R) Arc(TM) A770 Graphics",
		VendorID:             0x8086,
		DeviceID:             0x56A0,
		SharedSystemMemory:   16 << 30,
		DedicatedVideoMemory: 16 << 30,
		Integrated:           false,
		IsHardware:           true,
		DedicatedUsage:       2 << 30,
	}, {
		Name:     "Other",
		VendorID: 0x10de,
		DeviceID: 0x2882,
	}}
	runtimes := []RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.2"}}
	devices := buildWSLIntelDevices(adapters, runtimes, MemorySnapshot{Total: 16 << 30, Available: 6 << 30})
	if len(devices) != 2 {
		t.Fatalf("devices = %+v", devices)
	}
	igpu := devices[0]
	if igpu.Vendor != "intel" || igpu.Kind != "ze" || igpu.Accel != "xelp" ||
		igpu.FormFactor != "integrated" || !igpu.UnifiedMemory || !igpu.memoryAuthoritative {
		t.Fatalf("integrated device = %+v", igpu)
	}
	if igpu.MemoryTotal != 8<<30 || igpu.MemoryUsed != 1<<30 || igpu.MemoryFree != 6<<30 {
		t.Fatalf("integrated memory = %d/%d/%d", igpu.MemoryTotal, igpu.MemoryUsed, igpu.MemoryFree)
	}
	if len(igpu.Runtimes) != 2 || igpu.Runtimes[1].Name != "sycl" || igpu.RuntimeTag != "ze" {
		t.Fatalf("integrated runtimes = %+v tag=%q", igpu.Runtimes, igpu.RuntimeTag)
	}
	dgpu := devices[1]
	if dgpu.Accel != IntelArchXeHPG || dgpu.FormFactor != "discrete" || dgpu.UnifiedMemory {
		t.Fatalf("discrete device = %+v", dgpu)
	}
	if dgpu.MemoryTotal != 16<<30 || dgpu.MemoryUsed != 2<<30 || dgpu.MemoryFree != 14<<30 {
		t.Fatalf("discrete memory = %d/%d/%d", dgpu.MemoryTotal, dgpu.MemoryUsed, dgpu.MemoryFree)
	}
}

func TestBuildWSLIntelDevicesSYCLOnlyPrimary(t *testing.T) {
	devices := buildWSLIntelDevices([]wslIntelAdapter{{
		Name: "Intel(R) UHD Graphics 730", VendorID: 0x8086, DeviceID: 0x4682,
		SharedSystemMemory: 8 << 30, Integrated: true, IsHardware: true,
	}}, []RuntimeCapability{{Name: "sycl", Version: "2026.2"}}, MemorySnapshot{Available: 4 << 30})
	if len(devices) != 1 || devices[0].Kind != "ze" || devices[0].RuntimeTag != "sycl" ||
		len(devices[0].Runtimes) != 1 || devices[0].Runtimes[0].Name != "sycl" {
		t.Fatalf("sycl-only device = %+v", devices)
	}
}

func TestParseSYCLDevices(t *testing.T) {
	out := `[opencl:cpu][opencl:0] Intel(R) OpenCL, CPU [2026.2]
[level_zero:gpu][level_zero:0] Intel(R) OpenCL Graphics, Intel(R) UHD Graphics 730 32.0.101.7088 [1.3.30049]
[level_zero:gpu][level_zero:1] Intel(R) OpenCL Graphics, Intel(R) Arc(TM) A770 Graphics 32.0.101.7088 [1.3.30049]
[level_zero:cpu][level_zero:0] not a GPU
`
	got := parseSYCLDevices(out)
	if len(got) != 2 || got[0] != "[level_zero:gpu][level_zero:0] Intel(R) OpenCL Graphics, Intel(R) UHD Graphics 730 32.0.101.7088 [1.3.30049]" {
		t.Fatalf("sycl devices = %+v", got)
	}
	legacy := parseSYCLDevices("[level_zero:0] Intel(R) OpenCL Graphics, Intel(R) Arc(TM) A770 [1.3.29735]\n")
	if len(legacy) != 1 {
		t.Fatalf("legacy sycl devices = %+v", legacy)
	}
	newFormat := parseSYCLDevices("INFO: Output filtered by ONEAPI_DEVICE_SELECTOR environment variable, which is set to level_zero:*.\n\n" +
		"[level_zero:gpu] Intel(R) oneAPI Unified Runtime over Level-Zero, Intel(R) Graphics [0x4682] 12.2.0 [1.6.31294+20]\n")
	if len(newFormat) != 1 || !strings.HasPrefix(newFormat[0], "[level_zero:gpu] Intel(R) oneAPI") {
		t.Fatalf("new sycl format = %+v", newFormat)
	}
	if len(parseSYCLDevices("no devices\n")) != 0 {
		t.Fatal("unexpected devices")
	}
}

func TestParseZEDeviceProperties(t *testing.T) {
	buf := make([]byte, 512)
	binary.LittleEndian.PutUint32(buf[16:20], 1)      // GPU
	binary.LittleEndian.PutUint32(buf[20:24], 0x8086) // Intel
	binary.LittleEndian.PutUint32(buf[24:28], 0x4682) // UHD 730
	copy(buf[112:368], []byte("Intel(R) UHD Graphics 730"))
	id, ok := parseZEDeviceProperties(buf)
	if !ok || id.Type != 1 || id.VendorID != 0x8086 || id.DeviceID != 0x4682 ||
		id.Name != "Intel(R) UHD Graphics 730" {
		t.Fatalf("parsed properties = %+v ok=%v", id, ok)
	}
	if _, ok := parseZEDeviceProperties(buf[:100]); ok {
		t.Fatal("short properties buffer must be rejected")
	}
}

func TestWithEnvOverride(t *testing.T) {
	got := withEnvOverride([]string{"PATH=/bin", "ONEAPI_DEVICE_SELECTOR=opencl:cpu", "HOME=/root"}, "ONEAPI_DEVICE_SELECTOR", "level_zero:*")
	var matches []string
	for _, item := range got {
		if strings.HasPrefix(item, "ONEAPI_DEVICE_SELECTOR=") {
			matches = append(matches, item)
		}
	}
	if len(matches) != 1 || matches[0] != "ONEAPI_DEVICE_SELECTOR=level_zero:*" {
		t.Fatalf("env override = %v", got)
	}
	if got[0] != "PATH=/bin" || got[1] != "HOME=/root" {
		t.Fatalf("unrelated env changed: %v", got)
	}
}

func TestNormalizeSYCLRuntimeVersion(t *testing.T) {
	cases := map[string]string{
		"2026.3.1-677": "2026.3.1",
		"2026.2.0-863": "2026.2.0",
		"2026.2":       "2026.2",
		"":             "",
		"unknown":      "",
	}
	for raw, want := range cases {
		if got := normalizeSYCLRuntimeVersion(raw); got != want {
			t.Errorf("normalize(%q) = %q, want %q", raw, got, want)
		}
	}
}
