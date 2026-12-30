package gpu

import (
	"context"
	"testing"
)

func TestIntelArchForDevice(t *testing.T) {
	cases := []struct {
		deviceID uint32
		arch     string
		integ    bool
	}{
		{0x4682, IntelArchXeLP, true},   // Raptor Lake UHD 730
		{0x7D40, IntelArchXeLPG, true},  // Meteor Lake
		{0x6420, IntelArchXe2LPG, true}, // Lunar Lake
		{0xE20B, IntelArchXe2HPG, false},
		{0x56A0, IntelArchXeHPG, false},
		{0xFFFF, IntelArchXe, false}, // unknown stays generic, not guessed
	}
	for _, tc := range cases {
		arch, integ := IntelArchForDevice(tc.deviceID)
		if arch != tc.arch || integ != tc.integ {
			t.Errorf("IntelArchForDevice(0x%04X) = %q,%v want %q,%v", tc.deviceID, arch, integ, tc.arch, tc.integ)
		}
	}
	if !IsIntelArchToken("xelpg") || !IsIntelArchToken("xe3") || !IsIntelArchToken("xe") {
		t.Fatal("expected Intel arch tokens to be recognized")
	}
	if IsIntelArchToken("sm120") || IsIntelArchToken("gfx1151") {
		t.Fatal("non-Intel tokens must not be recognized as Intel arch tokens")
	}
}

func TestEffectiveIntelMemory(t *testing.T) {
	total, used, free := effectiveIntelMemory(true, 8<<30, 0, 1<<30, 0, 6<<30)
	if total != 8<<30 || used != 1<<30 || free != 6<<30 {
		t.Fatalf("integrated memory capped by host available = %d/%d/%d", total, used, free)
	}
	total, used, free = effectiveIntelMemory(true, 8<<30, 0, 1<<30, 0, 10<<30)
	if total != 8<<30 || used != 1<<30 || free != 7<<30 {
		t.Fatalf("integrated memory = %d/%d/%d", total, used, free)
	}
	total, used, free = effectiveIntelMemory(false, 0, 12<<30, 0, 2<<30, 1<<30)
	if total != 12<<30 || used != 2<<30 || free != 10<<30 {
		t.Fatalf("discrete memory = %d/%d/%d", total, used, free)
	}
}

func TestVisibilityEnvForRuntime(t *testing.T) {
	ze := VisibilityEnvForRuntime("ze", []string{"0", "1"})
	if len(ze) != 1 || ze[0] != "ZE_AFFINITY_MASK=0,1" {
		t.Fatalf("ze visibility = %v", ze)
	}
	sycl := VisibilityEnvForRuntime("sycl20262", []string{"1"})
	if len(sycl) != 1 || sycl[0] != "ONEAPI_DEVICE_SELECTOR=level_zero:1" {
		t.Fatalf("sycl visibility = %v", sycl)
	}
	if got := VisibilityEnvForRuntime("other", []string{"0"}); len(got) != 0 {
		t.Fatalf("unknown runtime visibility = %v", got)
	}
}

func TestRuntimeCapabilitiesIntelFallbackTokens(t *testing.T) {
	caps := RuntimeCapabilities([]Device{{Vendor: "intel", RuntimeTag: "ze"}})
	if len(caps) != 1 || caps[0].Name != "ze" || caps[0].Version != "" {
		t.Fatalf("ze caps = %+v", caps)
	}
	if caps := RuntimeCapabilities([]Device{{Vendor: "intel", Kind: "ze"}}); len(caps) != 0 {
		t.Fatalf("no-runtime Intel device must not fabricate capabilities: %+v", caps)
	}
	caps = RuntimeCapabilities([]Device{{Vendor: "intel", RuntimeTag: "sycl20262"}})
	if len(caps) != 1 || caps[0].Name != "sycl" || caps[0].Version != "20262" {
		t.Fatalf("sycl caps = %+v", caps)
	}
	caps = RuntimeCapabilities([]Device{{Vendor: "intel", Runtimes: []RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.2"}}}})
	if len(caps) != 2 {
		t.Fatalf("multi-runtime caps = %+v", caps)
	}
	if got := VisibilityEnvForRuntime("zenith", []string{"0"}); len(got) != 0 {
		t.Fatalf("invalid runtime prefix accepted: %v", got)
	}
}

func TestMonitorDoesNotOverwriteAuthoritativeUnifiedMemory(t *testing.T) {
	m := &Monitor{
		staticProbe: func(context.Context) ([]Device, error) {
			return []Device{{
				Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
				Accel: "xelp", UnifiedMemory: true, memoryAuthoritative: true,
				MemoryTotal: 8 << 30, MemoryUsed: 1 << 30, MemoryFree: 7 << 30,
				Runtimes: []RuntimeCapability{{Name: "ze"}},
			}}, nil
		},
		dynamicProbe: func(_ context.Context, static []Device) ([]Device, error) {
			return append([]Device(nil), static...), nil
		},
		memoryProbe: func() MemorySnapshot {
			return MemorySnapshot{Total: 16 << 30, Available: 12 << 30, Used: 4 << 30}
		},
	}
	got, err := m.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].MemoryTotal != 8<<30 || got[0].MemoryUsed != 1<<30 || got[0].MemoryFree != 7<<30 {
		t.Fatalf("authoritative unified memory overwritten: %+v", got)
	}
}

func TestMonitorSnapshotRuntimes(t *testing.T) {
	m := &Monitor{
		staticProbe: func(context.Context) ([]Device, error) { return nil, errTestProbe },
		fallbackProbe: func(context.Context) ([]Device, error) {
			return []Device{{
				Index: 0, Name: "Intel(R) UHD Graphics 730", Vendor: "intel", Kind: "ze",
				Accel: "xelp", RuntimeTag: "ze", UnifiedMemory: true, memoryAuthoritative: true,
				Runtimes: []RuntimeCapability{{Name: "ze"}, {Name: "sycl", Version: "2026.2"}},
			}}, nil
		},
		memoryProbe: func() MemorySnapshot { return MemorySnapshot{} },
	}
	snap, err := m.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Devices) != 1 || len(snap.Runtimes) != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}
}

var errTestProbe = context.Canceled
