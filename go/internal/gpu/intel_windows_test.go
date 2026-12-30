//go:build windows

package gpu

import (
	"context"
	"testing"
	"unsafe"
)

func TestDXGIAdapterDescLayout(t *testing.T) {
	// DXGI_ADAPTER_DESC1 is 312 bytes on x64; the COM vtable syscall path
	// writes directly into this struct.
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(dxgiAdapterDesc1{}) != 312 {
		t.Fatalf("dxgiAdapterDesc1 size = %d, want 312", unsafe.Sizeof(dxgiAdapterDesc1{}))
	}
}

func TestDXGIPresentVendors(t *testing.T) {
	cases := []struct {
		adapters      []dxgiAdapterDesc1
		nvidia, intel bool
	}{
		{nil, false, false},
		{[]dxgiAdapterDesc1{{VendorID: 0x1414}}, false, false},                   // Microsoft Basic Render
		{[]dxgiAdapterDesc1{{VendorID: 0x8086, Flags: 2}}, false, false},         // software adapter
		{[]dxgiAdapterDesc1{{VendorID: 0x10DE}, {VendorID: 0x8086}}, true, true}, // mixed host routes both
		{[]dxgiAdapterDesc1{{VendorID: 0x8086, DeviceID: 0x4682}}, false, true},  // Intel-only host
	}
	for i, tc := range cases {
		nv, in := dxgiPresentVendors(tc.adapters)
		if nv != tc.nvidia || in != tc.intel {
			t.Errorf("case %d = nvidia:%v intel:%v, want %v/%v", i, nv, in, tc.nvidia, tc.intel)
		}
	}
}

func TestDXGIHasVendor(t *testing.T) {
	adapters := []dxgiAdapterDesc1{
		{VendorID: 0x1414},
		{VendorID: 0x8086, Flags: 2},
		{VendorID: 0x8086, DeviceID: 0x4682},
	}
	if !dxgiHasVendor(adapters, 0x8086) {
		t.Fatal("hardware Intel adapter must be detected")
	}
	if dxgiHasVendor(adapters, 0x10DE) {
		t.Fatal("absent NVIDIA adapter must not be detected")
	}
	if id, ok := vendorIDForName("Intel"); !ok || id != 0x8086 {
		t.Fatalf("vendorIDForName = 0x%x,%v", id, ok)
	}
	if _, ok := vendorIDForName("unknown"); ok {
		t.Fatal("unknown vendor must not resolve")
	}
}

func TestHostHasVendorCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if HostHasVendor(ctx, "intel") {
		t.Fatal("cancelled context must not report a vendor")
	}
}

func TestProbeIntelFromAdaptersRejectsNonIntel(t *testing.T) {
	devs, err := probeIntelFromAdapters(context.Background(), []dxgiAdapterDesc1{{VendorID: 0x10DE, DeviceID: 0x2882}})
	if err == nil || len(devs) != 0 {
		t.Fatalf("non-Intel adapters must be rejected: devices=%+v err=%v", devs, err)
	}
}

func TestReorderDXGIAdaptersByZE(t *testing.T) {
	first := dxgiAdapterDesc1{VendorID: 0x8086, DeviceID: 0x56A0}
	second := dxgiAdapterDesc1{VendorID: 0x8086, DeviceID: 0x4682}
	nv := dxgiAdapterDesc1{VendorID: 0x10DE, DeviceID: 0x2882}
	ordered := reorderDXGIAdaptersByZE(
		[]dxgiAdapterDesc1{first, nv, second},
		[]zeDeviceIdentity{{Type: 1, VendorID: 0x8086, DeviceID: 0x4682}},
	)
	if len(ordered) != 3 || ordered[0].DeviceID != 0x4682 || ordered[1].DeviceID != 0x56A0 || ordered[2].DeviceID != 0x2882 {
		t.Fatalf("ordered adapters = %+v", ordered)
	}
	unchanged := reorderDXGIAdaptersByZE([]dxgiAdapterDesc1{first, second}, nil)
	if len(unchanged) != 2 || unchanged[0].DeviceID != 0x56A0 {
		t.Fatalf("nil ZE order = %+v", unchanged)
	}
}

func TestShouldProvisionIntelWSL(t *testing.T) {
	igpu := dxgiAdapterDesc1{VendorID: 0x8086, DeviceID: 0x4682}
	nv := dxgiAdapterDesc1{VendorID: 0x10DE, DeviceID: 0x2882}
	amd := dxgiAdapterDesc1{VendorID: 0x1002, DeviceID: 0x73DF}
	if !shouldProvisionIntelWSL([]dxgiAdapterDesc1{igpu}) {
		t.Fatal("Intel-only host should provision the WSL Intel runtime")
	}
	if shouldProvisionIntelWSL([]dxgiAdapterDesc1{igpu, nv}) {
		t.Fatal("hybrid Intel+NVIDIA host must not force Intel WSL provisioning")
	}
	if shouldProvisionIntelWSL([]dxgiAdapterDesc1{igpu, amd}) {
		t.Fatal("hybrid Intel+AMD host must not force Intel WSL provisioning")
	}
	if shouldProvisionIntelWSL([]dxgiAdapterDesc1{nv}) {
		t.Fatal("NVIDIA-only host must not provision the WSL Intel runtime")
	}
}

func TestPDHLuidNameRoundTrip(t *testing.T) {
	luid := dxgiLUID{LowPart: 0x0000CD8C, HighPart: 0}
	name := pdhInstanceName(luid)
	if name != "luid_0x00000000_0x0000CD8C_phys_0" {
		t.Fatalf("instance name = %q", name)
	}
	got, ok := parsePDHLuidName(name)
	if !ok || got != luid {
		t.Fatalf("parsed luid = %+v ok=%v", got, ok)
	}
	if _, ok := parsePDHLuidName("not-a-luid"); ok {
		t.Fatal("invalid instance name must not parse")
	}
}
