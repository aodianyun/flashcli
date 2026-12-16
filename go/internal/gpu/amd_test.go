package gpu

import "testing"

const amdStaticFixture = `GPU: 0
    ASIC:
        MARKET_NAME: AMD Radeon 8060S Graphics
        VENDOR_ID: 0x1002
        VENDOR_NAME: Advanced Micro Devices Inc. [AMD/ATI]
        DEVICE_ID: 0x1586
        NUM_COMPUTE_UNITS: 40
        TARGET_GRAPHICS_VERSION: gfx1151
    BUS:
        BDF: 0000:bd:00.0
        MAX_PCIE_WIDTH: 16
    DRIVER:
        NAME: amdgpu
        VERSION: N/A
    VRAM:
        TYPE: LPDDR5
        SIZE: 2048 MB
    CACHE_INFO:
        CACHE_0:
            CACHE_ACRONYM: L1D
`

const amdVersionFixture = "AMDSMI Tool: 27.2.0+2a0e6e67 | AMDSMI Library version: 27.2.0 | ROCm version: 10.2.0 | amdgpu version: N/A\n"

const rocmInfoFixture = `*******
Agent 1
*******
  Name:                    AMD RYZEN AI MAX+ 395 w/ Radeon 8060S
  Uuid:                    CPU-XX
  Marketing Name:          AMD RYZEN AI MAX+ 395 w/ Radeon 8060S
  Vendor Name:             CPU
  Device Type:             CPU
*******
Agent 2
*******
  Name:                    gfx1151
  Uuid:                    GPU-XX
  Marketing Name:          AMD Radeon 8060S Graphics
  Vendor Name:             AMD
  Device Type:             GPU
`

const rocmSMIFixture = `GPU[0]		: Card Series: 		AMD Radeon 8060S Graphics
GPU[0]		: GFX Version: 		gfx1151
GPU[0]		: VRAM Total Memory (B): 2147483648
`

func TestParseAMDStatic(t *testing.T) {
	sections := parseAMDStatic(amdStaticFixture)
	if len(sections) != 1 {
		t.Fatalf("sections = %d", len(sections))
	}
	s := sections[0]
	if s.GFX != "gfx1151" || s.MarketName != "AMD Radeon 8060S Graphics" {
		t.Fatalf("asic = %+v", s)
	}
	if s.BDF != "0000:bd:00.0" || s.VRAMType != "LPDDR5" || s.VRAMSizeMB != 2048 {
		t.Fatalf("bus/vram = %+v", s)
	}
	if s.ComputeUnit != 40 {
		t.Fatalf("compute units = %d", s.ComputeUnit)
	}
}

func TestParseROCmVersion(t *testing.T) {
	if got := parseROCmVersion(amdVersionFixture); got != "102" {
		t.Fatalf("rocm tag = %q", got)
	}
	if got := parseROCmVersion("no version"); got != "" {
		t.Fatalf("missing version = %q", got)
	}
}

func TestParseROCmInfo(t *testing.T) {
	gfx, model := parseROCmInfo(rocmInfoFixture)
	if gfx != "gfx1151" || model != "AMD Radeon 8060S Graphics" {
		t.Fatalf("rocminfo = %q, %q", gfx, model)
	}
}

func TestParseROCmSMI(t *testing.T) {
	gfx, model := parseROCmSMI(rocmSMIFixture)
	if gfx != "gfx1151" || model != "AMD Radeon 8060S Graphics" {
		t.Fatalf("rocm-smi = %q, %q", gfx, model)
	}
}

func TestDecodeGFXTarget(t *testing.T) {
	cases := map[int]string{
		110501: "gfx1151",
		90402:  "gfx942",
		110000: "gfx1100",
		90010:  "gfx90a",
	}
	for in, want := range cases {
		if got := decodeGFXTarget(in); got != want {
			t.Errorf("decodeGFXTarget(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestIsUnifiedMemory(t *testing.T) {
	cases := []struct {
		name     string
		vramType string
		vram     int64
		gtt      int64
		want     bool
	}{
		{"strix halo", "LPDDR5", 2 << 30, 120 << 30, true},
		{"mi300", "HBM3", 192 << 30, 16 << 30, false},
		{"rx7900", "GDDR6", 24 << 30, 16 << 30, false},
		{"unknown small", "UNKNOWN", 2 << 30, 120 << 30, true},
		{"unknown large", "UNKNOWN", 24 << 30, 16 << 30, false},
	}
	for _, tc := range cases {
		if got := isUnifiedMemory(tc.vramType, tc.vram, tc.gtt); got != tc.want {
			t.Errorf("%s: isUnifiedMemory = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDeviceFromCardUnifiedFallback(t *testing.T) {
	card := drmCard{
		Card: "card1", UUID: "abcd",
		VRAMTotal: 2 << 30, VRAMUsed: 1 << 30,
		GTTTotal: 120 << 30, GTTUsed: 2 << 30,
	}
	dev := deviceFromCard(0, card, amdSection{GFX: "gfx1151", MarketName: "Radeon", VRAMType: "LPDDR5"}, "102")
	if !dev.UnifiedMemory {
		t.Fatal("expected unified memory")
	}
	// VRAM+GTT is only the fallback when the shared host snapshot is absent;
	// fillUnifiedMemory normally replaces this with the host memory pool.
	if dev.MemoryTotal != 122<<30 || dev.MemoryFree != 119<<30 {
		t.Fatalf("memory = total %d free %d", dev.MemoryTotal, dev.MemoryFree)
	}
	if dev.Vendor != "amd" || dev.Kind != "rocm" || dev.Accel != "gfx1151" || dev.RuntimeTag != "102" {
		t.Fatalf("identity = %+v", dev)
	}
}

func TestROCMTagFromEnv(t *testing.T) {
	t.Setenv("FLASHCLI_ROCM_TAG", "rocm102")
	if got := rocmTagFromEnv(); got != "102" {
		t.Fatalf("env tag = %q", got)
	}
	t.Setenv("FLASHCLI_ROCM_TAG", "63")
	if got := rocmTagFromEnv(); got != "63" {
		t.Fatalf("env tag = %q", got)
	}
}

func TestCleanAMDGPUUUID(t *testing.T) {
	cases := map[string]string{
		"0x0":     "",
		"GPU-XX":  "",
		"N/A":     "",
		"":        "",
		"abcd123": "abcd123",
	}
	for in, want := range cases {
		if got := cleanAMDGPUUUID(in); got != want {
			t.Errorf("cleanAMDGPUUUID(%q) = %q, want %q", in, got, want)
		}
	}
}
