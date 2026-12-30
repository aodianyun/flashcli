//go:build linux

package gpu

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func fillZEProperties(buf *byte, deviceType, vendorID, deviceID uint32, name string) {
	raw := unsafe.Slice(buf, 512)
	clear(raw)
	binary.LittleEndian.PutUint32(raw[0:4], wslZEStructDevProps)
	binary.LittleEndian.PutUint32(raw[16:20], deviceType)
	binary.LittleEndian.PutUint32(raw[20:24], vendorID)
	binary.LittleEndian.PutUint32(raw[24:28], deviceID)
	copy(raw[112:368], []byte(name))
}

func TestReadWSLZEDevice(t *testing.T) {
	t.Run("preferred struct type", func(t *testing.T) {
		var seen uint32
		c := &wslZERuntime{zeDeviceGetProps: func(_ uintptr, buf *byte) int32 {
			seen = binary.LittleEndian.Uint32(unsafe.Slice(buf, 4))
			fillZEProperties(buf, 1, 0x8086, 0x4682, "Intel(R) UHD Graphics 730")
			return 0
		}}
		id, ok := readWSLZEDevice(c, 1)
		if !ok || seen != wslZEStructDevProps || id.Type != 1 || id.VendorID != 0x8086 ||
			id.DeviceID != 0x4682 || id.Name != "Intel(R) UHD Graphics 730" {
			t.Fatalf("id=%+v ok=%v seen=0x%x", id, ok, seen)
		}
	})
	t.Run("legacy fallback and vendor default", func(t *testing.T) {
		var calls int
		c := &wslZERuntime{zeDeviceGetProps: func(_ uintptr, buf *byte) int32 {
			calls++
			stype := binary.LittleEndian.Uint32(unsafe.Slice(buf, 4))
			if stype == wslZEStructDevProps {
				return 1
			}
			fillZEProperties(buf, 1, 0, 0x56A0, "Intel(R) Arc(TM) A770 Graphics")
			return 0
		}}
		id, ok := readWSLZEDevice(c, 1)
		if !ok || calls != 2 || id.VendorID != 0x8086 || id.DeviceID != 0x56A0 {
			t.Fatalf("id=%+v ok=%v calls=%d", id, ok, calls)
		}
	})
	t.Run("non-gpu and failure", func(t *testing.T) {
		c := &wslZERuntime{zeDeviceGetProps: func(_ uintptr, buf *byte) int32 {
			fillZEProperties(buf, 2, 0x8086, 0x4682, "CPU")
			return 0
		}}
		if _, ok := readWSLZEDevice(c, 1); ok {
			t.Fatal("non-GPU device must be rejected")
		}
		c.zeDeviceGetProps = func(uintptr, *byte) int32 { return 1 }
		if _, ok := readWSLZEDevice(c, 1); ok {
			t.Fatal("failed property query must be rejected")
		}
	})
}

func TestProbeWSLZE(t *testing.T) {
	oldLoad := wslLoadZE
	t.Cleanup(func() { wslLoadZE = oldLoad })
	var deviceID uint32 = 0x4682
	driverHandle := uintptr(0x1111)
	deviceHandle := uintptr(0x2222)
	fake := &wslZERuntime{
		zeInit: func(flags uint32) int32 {
			if flags != wslZEInitGPUOnly {
				return 1
			}
			return 0
		},
		zeDriverGet: func(count *uint32, handles *uintptr) int32 {
			if handles == nil {
				*count = 1
				return 0
			}
			*handles = driverHandle
			return 0
		},
		zeDeviceGet: func(driver uintptr, count *uint32, handles *uintptr) int32 {
			if driver != driverHandle {
				return 1
			}
			if handles == nil {
				*count = 1
				return 0
			}
			*handles = deviceHandle
			return 0
		},
		zeDeviceGetProps: func(handle uintptr, buf *byte) int32 {
			if handle != deviceHandle {
				return 1
			}
			fillZEProperties(buf, 1, 0x8086, deviceID, "Intel(R) UHD Graphics 730")
			return 0
		},
	}
	wslLoadZE = func() (*wslZERuntime, error) { return fake, nil }
	caps, devices, err := probeWSLZE(context.Background())
	if err != nil || len(caps) != 1 || caps[0].Name != "ze" || len(devices) != 1 || devices[0].DeviceID != 0x4682 {
		t.Fatalf("caps=%+v devices=%+v err=%v", caps, devices, err)
	}

	wslLoadZE = func() (*wslZERuntime, error) { return nil, errors.New("loader missing") }
	if _, _, err := probeWSLZE(context.Background()); err == nil {
		t.Fatal("missing loader must fail")
	}

	fake.zeInit = func(uint32) int32 { return 7 }
	wslLoadZE = func() (*wslZERuntime, error) { return fake, nil }
	if _, _, err := probeWSLZE(context.Background()); err == nil || !strings.Contains(err.Error(), "zeInit") {
		t.Fatalf("zeInit failure = %v", err)
	}

	fake.zeInit = func(uint32) int32 { return 0 }
	fake.zeDriverGet = func(count *uint32, _ *uintptr) int32 { *count = 0; return 0 }
	if _, _, err := probeWSLZE(context.Background()); err == nil || !strings.Contains(err.Error(), "zeDriverGet") {
		t.Fatalf("zeDriverGet failure = %v", err)
	}

	fake.zeDriverGet = func(count *uint32, handles *uintptr) int32 {
		if handles == nil {
			*count = 1
		} else {
			*handles = driverHandle
		}
		return 0
	}
	fake.zeDeviceGet = func(uintptr, *uint32, *uintptr) int32 { return 1 }
	if _, _, err := probeWSLZE(context.Background()); err == nil || !strings.Contains(err.Error(), "no GPU devices") {
		t.Fatalf("no device failure = %v", err)
	}
}

func writeFakeSYCLls(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sycl-ls")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProbeWSLSYCL(t *testing.T) {
	oldFind, oldVersion := wslFindSYCLls, wslDetectSYCLVersion
	t.Cleanup(func() { wslFindSYCLls, wslDetectSYCLVersion = oldFind, oldVersion })
	wslDetectSYCLVersion = func(context.Context) string { return "2026.3.1" }

	wslFindSYCLls = func() string { return "" }
	if _, err := probeWSLSYCL(context.Background()); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("missing sycl-ls error = %v", err)
	}

	wslFindSYCLls = func() string {
		return writeFakeSYCLls(t, `if [ "$ONEAPI_DEVICE_SELECTOR" != "level_zero:*" ]; then exit 2; fi
printf '%s\n' '[level_zero:gpu] Intel(R) oneAPI Unified Runtime over Level-Zero, Intel(R) Graphics [0x4682] 12.2.0 [1.6.31294+20]'
`)
	}
	caps, err := probeWSLSYCL(context.Background())
	if err != nil || len(caps) != 1 || caps[0].Name != "sycl" || caps[0].Version != "2026.3.1" {
		t.Fatalf("caps=%+v err=%v", caps, err)
	}

	wslFindSYCLls = func() string { return writeFakeSYCLls(t, "echo probe failure >&2\nexit 3\n") }
	if _, err := probeWSLSYCL(context.Background()); err == nil || !strings.Contains(err.Error(), "probe failure") {
		t.Fatalf("sycl-ls failure = %v", err)
	}

	wslFindSYCLls = func() string { return writeFakeSYCLls(t, "echo '[opencl:cpu][opencl:0] CPU'\n") }
	if _, err := probeWSLSYCL(context.Background()); err == nil || !strings.Contains(err.Error(), "no Level Zero GPU") {
		t.Fatalf("no device error = %v", err)
	}
}

func TestProbeWSLRuntimeCapabilitiesCache(t *testing.T) {
	oldZE, oldSYCL := wslProbeZE, wslProbeSYCL
	t.Cleanup(func() {
		wslProbeZE, wslProbeSYCL = oldZE, oldSYCL
		wslRuntimeMu.Lock()
		wslRuntimeCache = wslRuntimeProbeCache{}
		wslRuntimeMu.Unlock()
	})
	wslRuntimeMu.Lock()
	wslRuntimeCache = wslRuntimeProbeCache{}
	wslRuntimeMu.Unlock()

	zeCalls, syclCalls := 0, 0
	wslProbeZE = func(ctx context.Context) ([]RuntimeCapability, []zeDeviceIdentity, error) {
		zeCalls++
		return []RuntimeCapability{{Name: "ze"}}, []zeDeviceIdentity{{Type: 1, VendorID: 0x8086, DeviceID: 0x4682}}, nil
	}
	wslProbeSYCL = func(ctx context.Context) ([]RuntimeCapability, error) {
		syclCalls++
		return []RuntimeCapability{{Name: "sycl", Version: "2026.3.1"}}, nil
	}
	caps, devices := probeWSLRuntimeCapabilities(context.Background())
	if len(caps) != 2 || len(devices) != 1 || zeCalls != 1 || syclCalls != 1 {
		t.Fatalf("first probe caps=%+v devices=%+v calls=%d/%d", caps, devices, zeCalls, syclCalls)
	}
	caps, devices = probeWSLRuntimeCapabilities(context.Background())
	if len(caps) != 2 || len(devices) != 1 || zeCalls != 1 || syclCalls != 1 {
		t.Fatalf("cached probe caps=%+v devices=%+v calls=%d/%d", caps, devices, zeCalls, syclCalls)
	}
	wslRuntimeMu.Lock()
	wslRuntimeCache.at = time.Now().Add(-2 * wslRuntimeCacheTTL)
	wslRuntimeMu.Unlock()
	if _, _ = probeWSLRuntimeCapabilities(context.Background()); zeCalls != 2 || syclCalls != 2 {
		t.Fatalf("expired cache calls=%d/%d", zeCalls, syclCalls)
	}

	// A cancelled probe must not poison the cache with a missing-runtime result.
	wslRuntimeMu.Lock()
	wslRuntimeCache = wslRuntimeProbeCache{}
	wslRuntimeMu.Unlock()
	wslProbeZE = func(ctx context.Context) ([]RuntimeCapability, []zeDeviceIdentity, error) {
		return nil, nil, ctx.Err()
	}
	wslProbeSYCL = func(ctx context.Context) ([]RuntimeCapability, error) { return nil, ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if caps, devices := probeWSLRuntimeCapabilities(ctx); len(caps) != 0 || len(devices) != 0 {
		t.Fatalf("cancelled probe = %+v/%+v", caps, devices)
	}
	wslRuntimeMu.Lock()
	cachedAt := wslRuntimeCache.at
	wslRuntimeMu.Unlock()
	if !cachedAt.IsZero() {
		t.Fatal("cancelled probe must not populate the runtime cache")
	}
}
