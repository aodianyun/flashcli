//go:build linux

package gpu

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	wslDXCorePath       = "/usr/lib/wsl/lib/libdxcore.so"
	wslDXGDevicePath    = "/dev/dxg"
	wslZEInitGPUOnly    = 0
	wslZEStructDevProps = 0x00020006 // ZE_STRUCTURE_TYPE_DEVICE_PROPERTIES_1_2
	wslZEStructLegacy   = 0x3        // ZE_STRUCTURE_TYPE_DEVICE_PROPERTIES
)

var (
	wslStat              = os.Stat
	wslLoadZE            = loadWSLZE
	wslProbeZE           = probeWSLZE
	wslProbeSYCL         = probeWSLSYCL
	wslFindSYCLls        = findSYCLls
	wslDetectSYCLVersion = detectSYCLRuntimeVersion

	wslZEInitOnce sync.Once
	wslZEClient   *wslZERuntime
	wslZEErr      error

	wslRuntimeMu    sync.Mutex
	wslRuntimeCache wslRuntimeProbeCache
)

const wslRuntimeCacheTTL = 30 * time.Second

type wslRuntimeProbeCache struct {
	at        time.Time
	caps      []RuntimeCapability
	zeDevices []zeDeviceIdentity
}

type wslGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	wslIIDDXCoreAdapterFactory = wslGUID{0x78ee5945, 0xc36e, 0x4b13, [8]byte{0xa6, 0x69, 0x00, 0x5d, 0xd1, 0x1c, 0x0f, 0x06}}
	wslIIDDXCoreAdapterList    = wslGUID{0x526c7776, 0x40e9, 0x459b, [8]byte{0xb7, 0x11, 0xf3, 0x2a, 0xd7, 0x6d, 0xfc, 0x28}}
	wslIIDDXCoreAdapter        = wslGUID{0xf0db4c7f, 0xfe5a, 0x42a2, [8]byte{0xbd, 0x62, 0xf2, 0xa6, 0xcf, 0x6f, 0xc8, 0x3e}}

	wslDXCoreGPUAttribute      = wslGUID{0xb69eb219, 0x3ded, 0x4464, [8]byte{0x97, 0x9f, 0xa0, 0x0b, 0xd4, 0x68, 0x70, 0x06}}
	wslDXCoreD3D12Graphics     = wslGUID{0x0c9ece4d, 0x2f6e, 0x4f01, [8]byte{0x8c, 0x96, 0xe8, 0x9e, 0x33, 0x1b, 0x47, 0xb1}}
	wslDXCoreD3D12Compute      = wslGUID{0x248e2800, 0xa793, 0x4724, [8]byte{0xab, 0xaa, 0x23, 0xa6, 0xde, 0x1b, 0xe0, 0x90}}
	wslDXCoreAdapterAttributes = []wslGUID{wslDXCoreGPUAttribute, wslDXCoreD3D12Graphics, wslDXCoreD3D12Compute}
)

const (
	// IDXCoreAdapterFactory / IDXCoreAdapterList / IDXCoreAdapter COM methods.
	wslCOMRelease              = 2
	wslCOMCreateAdapterList    = 3
	wslCOMGetAdapter           = 3
	wslCOMGetAdapterCount      = 4
	wslCOMIsValid              = 3
	wslCOMIsPropertySupported  = 5
	wslCOMGetProperty          = 6
	wslCOMGetPropertySize      = 7
	wslCOMIsQueryStateSupport  = 8
	wslCOMQueryState           = 9
	wslDXCorePropInstanceLuid  = 0
	wslDXCorePropDriverVersion = 1
	wslDXCorePropDescription   = 2
	wslDXCorePropHardwareID    = 3
	wslDXCorePropDedicatedMem  = 7
	wslDXCorePropDedicatedSys  = 8
	wslDXCorePropSharedSys     = 9
	wslDXCorePropIsHardware    = 11
	wslDXCorePropIsIntegrated  = 12
	wslDXCoreStateMemoryBudget = 1
	wslDXCoreSegmentLocal      = 0
)

type wslDXCoreNodeGroup struct {
	NodeIndex    uint32
	SegmentGroup uint32
}

type wslDXCoreMemoryBudget struct {
	Budget                  uint64
	CurrentUsage            uint64
	AvailableForReservation uint64
	CurrentReservation      uint64
}

func wslHRESULT(r uintptr) int32 { return int32(uint32(r)) }

func wslBoolResult(r uintptr) bool { return r&0xff != 0 }

// wslCOMCall invokes one virtual method on a COM object returned by
// libdxcore.so. purego cannot pass/return COM interfaces directly, so the
// vtable slot is resolved manually; all arguments are ABI-width words on
// Linux x86_64.
func wslCOMCall(obj uintptr, index int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, obj)
	callArgs = append(callArgs, args...)
	r1, _, _ := purego.SyscallN(fn, callArgs...)
	return r1
}

func wslRelease(obj uintptr) {
	if obj != 0 {
		_ = wslCOMCall(obj, wslCOMRelease)
	}
}

func readWSLProperty(adapter uintptr, prop uint32) ([]byte, bool) {
	if !wslBoolResult(wslCOMCall(adapter, wslCOMIsPropertySupported, uintptr(prop))) {
		return nil, false
	}
	var size uintptr
	hr := wslHRESULT(wslCOMCall(adapter, wslCOMGetPropertySize, uintptr(prop), uintptr(unsafe.Pointer(&size))))
	runtime.KeepAlive(&size)
	if hr < 0 || size == 0 || size > 1<<20 {
		return nil, false
	}
	buf := make([]byte, size)
	hr = wslHRESULT(wslCOMCall(adapter, wslCOMGetProperty, uintptr(prop), size, uintptr(unsafe.Pointer(&buf[0]))))
	runtime.KeepAlive(buf)
	if hr < 0 {
		return nil, false
	}
	return buf, true
}

func queryWSLMemoryBudget(adapter uintptr) (wslDXCoreMemoryBudget, bool) {
	if !wslBoolResult(wslCOMCall(adapter, wslCOMIsQueryStateSupport, uintptr(wslDXCoreStateMemoryBudget))) {
		return wslDXCoreMemoryBudget{}, false
	}
	in := wslDXCoreNodeGroup{NodeIndex: 0, SegmentGroup: wslDXCoreSegmentLocal}
	var out wslDXCoreMemoryBudget
	hr := wslHRESULT(wslCOMCall(
		adapter,
		wslCOMQueryState,
		uintptr(wslDXCoreStateMemoryBudget),
		uintptr(unsafe.Sizeof(in)),
		uintptr(unsafe.Pointer(&in)),
		uintptr(unsafe.Sizeof(out)),
		uintptr(unsafe.Pointer(&out)),
	))
	runtime.KeepAlive(&in)
	runtime.KeepAlive(&out)
	if hr < 0 {
		return wslDXCoreMemoryBudget{}, false
	}
	return out, true
}

func readWSLDXCoreAdapter(adapter uintptr) (wslIntelAdapter, bool) {
	if !wslBoolResult(wslCOMCall(adapter, wslCOMIsValid)) {
		return wslIntelAdapter{}, false
	}
	hw, ok := readWSLProperty(adapter, wslDXCorePropHardwareID)
	if !ok || len(hw) < 8 {
		return wslIntelAdapter{}, false
	}
	vendor := binary.LittleEndian.Uint32(hw[0:4])
	device := binary.LittleEndian.Uint32(hw[4:8])
	if vendor != 0x8086 {
		return wslIntelAdapter{}, false
	}
	out := wslIntelAdapter{VendorID: vendor, DeviceID: device, IsHardware: true}
	if raw, ok := readWSLProperty(adapter, wslDXCorePropDescription); ok {
		out.Name = decodeWSLDXCoreString(raw)
	}
	if raw, ok := readWSLProperty(adapter, wslDXCorePropDriverVersion); ok {
		out.DriverVersion = parseWSLDXCoreDriverVersion(raw)
	}
	readU64 := func(prop uint32) uint64 {
		raw, ok := readWSLProperty(adapter, prop)
		if !ok || len(raw) < 8 {
			return 0
		}
		return binary.LittleEndian.Uint64(raw[0:8])
	}
	out.DedicatedVideoMemory = readU64(wslDXCorePropDedicatedMem)
	out.DedicatedSystemMemory = readU64(wslDXCorePropDedicatedSys)
	out.SharedSystemMemory = readU64(wslDXCorePropSharedSys)
	if raw, ok := readWSLProperty(adapter, wslDXCorePropIsIntegrated); ok && len(raw) > 0 {
		out.Integrated = raw[0] != 0
	}
	if raw, ok := readWSLProperty(adapter, wslDXCorePropIsHardware); ok && len(raw) > 0 {
		out.IsHardware = raw[0] != 0
	}
	if !out.IsHardware {
		return wslIntelAdapter{}, false
	}
	if budget, ok := queryWSLMemoryBudget(adapter); ok {
		if out.Integrated {
			out.SharedUsage = budget.CurrentUsage
		} else {
			out.DedicatedUsage = budget.CurrentUsage
		}
	}
	return out, true
}

// enumerateWSLDXCoreAdapters reads Intel adapters directly from the WSL
// DXCore/D3DKMT bridge (libdxcore.so). It never calls a Windows-side helper.
func enumerateWSLDXCoreAdapters() ([]wslIntelAdapter, error) {
	if _, err := os.Stat(wslDXGDevicePath); err != nil {
		return nil, fmt.Errorf("wsl intel: %s is unavailable: %w", wslDXGDevicePath, err)
	}
	if _, err := os.Stat(wslDXCorePath); err != nil {
		return nil, fmt.Errorf("wsl intel: DXCore bridge is unavailable: %w", err)
	}
	handle, err := purego.Dlopen(wslDXCorePath, purego.RTLD_NOW)
	if err != nil {
		return nil, fmt.Errorf("wsl intel: load libdxcore.so: %w", err)
	}
	defer func() { _ = purego.Dlclose(handle) }()
	sym, err := purego.Dlsym(handle, "DXCoreCreateAdapterFactory")
	if err != nil {
		return nil, fmt.Errorf("wsl intel: DXCoreCreateAdapterFactory: %w", err)
	}
	var factory uintptr
	iidFactory := wslIIDDXCoreAdapterFactory
	hr := wslHRESULT(puregoSyscallN(sym, uintptr(unsafe.Pointer(&iidFactory)), uintptr(unsafe.Pointer(&factory))))
	runtime.KeepAlive(&iidFactory)
	if hr < 0 || factory == 0 {
		return nil, fmt.Errorf("wsl intel: DXCoreCreateAdapterFactory: hr=0x%08x", uint32(hr))
	}
	defer wslRelease(factory)

	var list uintptr
	var lastHR int32
	for _, attr := range wslDXCoreAdapterAttributes {
		attrCopy := attr
		iidList := wslIIDDXCoreAdapterList
		lastHR = wslHRESULT(wslCOMCall(
			factory,
			wslCOMCreateAdapterList,
			uintptr(1),
			uintptr(unsafe.Pointer(&attrCopy)),
			uintptr(unsafe.Pointer(&iidList)),
			uintptr(unsafe.Pointer(&list)),
		))
		runtime.KeepAlive(&attrCopy)
		runtime.KeepAlive(&iidList)
		if lastHR >= 0 && list != 0 {
			break
		}
		list = 0
	}
	if lastHR < 0 || list == 0 {
		return nil, fmt.Errorf("wsl intel: DXCore CreateAdapterList failed: hr=0x%08x", uint32(lastHR))
	}
	defer wslRelease(list)

	count := uint32(wslCOMCall(list, wslCOMGetAdapterCount))
	if count > 64 {
		count = 64
	}
	var out []wslIntelAdapter
	for i := uint32(0); i < count; i++ {
		var adapter uintptr
		iidAdapter := wslIIDDXCoreAdapter
		hr = wslHRESULT(wslCOMCall(
			list,
			wslCOMGetAdapter,
			uintptr(i),
			uintptr(unsafe.Pointer(&iidAdapter)),
			uintptr(unsafe.Pointer(&adapter)),
		))
		runtime.KeepAlive(&iidAdapter)
		if hr < 0 || adapter == 0 {
			continue
		}
		if item, ok := readWSLDXCoreAdapter(adapter); ok {
			out = append(out, item)
		}
		wslRelease(adapter)
	}
	if len(out) == 0 {
		return nil, errors.New("intel: no Intel GPU detected")
	}
	return out, nil
}

func puregoSyscallN(fn uintptr, args ...uintptr) uintptr {
	r1, _, _ := purego.SyscallN(fn, args...)
	return r1
}

type wslZERuntime struct {
	handle           uintptr
	zeInit           func(uint32) int32
	zeDriverGet      func(*uint32, *uintptr) int32
	zeDeviceGet      func(uintptr, *uint32, *uintptr) int32
	zeDeviceGetProps func(uintptr, *byte) int32
}

func loadWSLZE() (*wslZERuntime, error) {
	wslZEInitOnce.Do(func() {
		candidates := []string{
			"libze_loader.so.1",
			"/usr/lib/x86_64-linux-gnu/libze_loader.so.1",
			"libze_loader.so",
			"/usr/lib/x86_64-linux-gnu/libze_loader.so",
		}
		var lastErr error
		for _, path := range candidates {
			if strings.Contains(path, "/") {
				if _, err := os.Stat(path); err != nil {
					continue
				}
			}
			handle, err := purego.Dlopen(path, purego.RTLD_NOW)
			if err != nil {
				lastErr = err
				continue
			}
			c := &wslZERuntime{handle: handle}
			required := []struct {
				name string
				ptr  any
			}{
				{"zeInit", &c.zeInit},
				{"zeDriverGet", &c.zeDriverGet},
				{"zeDeviceGet", &c.zeDeviceGet},
				{"zeDeviceGetProperties", &c.zeDeviceGetProps},
			}
			ok := true
			for _, item := range required {
				sym, err := purego.Dlsym(handle, item.name)
				if err != nil {
					lastErr = err
					ok = false
					break
				}
				purego.RegisterFunc(item.ptr, sym)
			}
			if !ok {
				_ = purego.Dlclose(handle)
				continue
			}
			wslZEClient = c
			return
		}
		if lastErr == nil {
			lastErr = errors.New("level-zero loader unavailable")
		}
		wslZEErr = lastErr
	})
	if wslZEClient == nil {
		return nil, wslZEErr
	}
	return wslZEClient, nil
}

func probeWSLZE(ctx context.Context) ([]RuntimeCapability, []zeDeviceIdentity, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	c, err := wslLoadZE()
	if err != nil {
		return nil, nil, err
	}
	if ret := c.zeInit(wslZEInitGPUOnly); ret != 0 {
		return nil, nil, fmt.Errorf("wsl intel: zeInit failed: %d", ret)
	}
	var driverCount uint32
	if ret := c.zeDriverGet(&driverCount, nil); ret != 0 || driverCount == 0 {
		return nil, nil, fmt.Errorf("wsl intel: zeDriverGet failed: %d", ret)
	}
	if driverCount > 64 {
		driverCount = 64
	}
	drivers := make([]uintptr, driverCount)
	if ret := c.zeDriverGet(&driverCount, &drivers[0]); ret != 0 {
		return nil, nil, fmt.Errorf("wsl intel: zeDriverGet handles failed: %d", ret)
	}
	if driverCount > uint32(len(drivers)) {
		driverCount = uint32(len(drivers))
	}
	var devices []zeDeviceIdentity
	for _, driver := range drivers[:driverCount] {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		var count uint32
		if ret := c.zeDeviceGet(driver, &count, nil); ret != 0 || count == 0 {
			continue
		}
		if count > 64 {
			count = 64
		}
		handles := make([]uintptr, count)
		if ret := c.zeDeviceGet(driver, &count, &handles[0]); ret != 0 {
			continue
		}
		if count > uint32(len(handles)) {
			count = uint32(len(handles))
		}
		for _, handle := range handles[:count] {
			if id, ok := readWSLZEDevice(c, handle); ok {
				devices = append(devices, id)
			}
		}
	}
	if len(devices) == 0 {
		return nil, nil, errors.New("wsl intel: Level Zero exposed no GPU devices")
	}
	return []RuntimeCapability{{Name: "ze"}}, devices, nil
}

func readWSLZEDevice(c *wslZERuntime, handle uintptr) (zeDeviceIdentity, bool) {
	for _, stype := range []uint32{wslZEStructDevProps, wslZEStructLegacy} {
		buf := make([]byte, 512)
		binary.LittleEndian.PutUint32(buf[0:4], stype)
		if ret := c.zeDeviceGetProps(handle, &buf[0]); ret != 0 {
			continue
		}
		id, ok := parseZEDeviceProperties(buf)
		if !ok {
			return zeDeviceIdentity{}, false
		}
		if id.Type != 0 && id.Type != 1 { // only ZE_DEVICE_TYPE_GPU
			return zeDeviceIdentity{}, false
		}
		if id.VendorID == 0 {
			id.VendorID = 0x8086
		}
		return id, true
	}
	return zeDeviceIdentity{}, false
}

func findSYCLls() string {
	if p, err := exec.LookPath("sycl-ls"); err == nil {
		return p
	}
	for _, p := range []string{
		"/opt/intel/oneapi/compiler/latest/bin/sycl-ls",
		"/opt/intel/oneapi/compiler/latest/linux/bin/sycl-ls",
		"/usr/local/bin/sycl-ls",
		"/usr/bin/sycl-ls",
	} {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func detectSYCLRuntimeVersion(ctx context.Context) string {
	for _, pkg := range []string{
		"intel-oneapi-compiler-dpcpp-cpp-runtime",
		"intel-oneapi-runtime-dpcpp-cpp",
		"intel-oneapi-runtime-dpcpp-cpp-common",
	} {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		out, err := exec.CommandContext(c, "dpkg-query", "-W", "-f=${Version}", pkg).Output()
		cancel()
		if err != nil {
			continue
		}
		if ver := normalizeSYCLRuntimeVersion(string(out)); ver != "" {
			return ver
		}
	}
	return ""
}

func probeWSLSYCL(ctx context.Context) ([]RuntimeCapability, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := wslFindSYCLls()
	if path == "" {
		return nil, errors.New("wsl intel: sycl-ls unavailable")
	}
	c, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, path)
	cmd.Env = withEnvOverride(os.Environ(), "ONEAPI_DEVICE_SELECTOR", "level_zero:*")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("wsl intel: sycl-ls: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if len(parseSYCLDevices(string(out))) == 0 {
		return nil, errors.New("wsl intel: sycl-ls reported no Level Zero GPU")
	}
	return []RuntimeCapability{{Name: "sycl", Version: wslDetectSYCLVersion(ctx)}}, nil
}

// probeWSLRuntimeCapabilities caches only the slow-changing runtime
// capability set and Level Zero device order for a short TTL; DXCore memory
// usage is still queried fresh on every probe.
func probeWSLRuntimeCapabilities(ctx context.Context) ([]RuntimeCapability, []zeDeviceIdentity) {
	now := time.Now()
	wslRuntimeMu.Lock()
	if !wslRuntimeCache.at.IsZero() && now.Sub(wslRuntimeCache.at) < wslRuntimeCacheTTL {
		caps := append([]RuntimeCapability(nil), wslRuntimeCache.caps...)
		devices := append([]zeDeviceIdentity(nil), wslRuntimeCache.zeDevices...)
		wslRuntimeMu.Unlock()
		return caps, devices
	}
	wslRuntimeMu.Unlock()

	var runtimes []RuntimeCapability
	var zeDevices []zeDeviceIdentity
	if caps, devices, err := wslProbeZE(ctx); err == nil && len(caps) > 0 {
		runtimes = append(runtimes, caps...)
		zeDevices = devices
	}
	if caps, err := wslProbeSYCL(ctx); err == nil && len(caps) > 0 {
		runtimes = append(runtimes, caps...)
	}
	if ctx.Err() != nil {
		// Do not cache a partially cancelled probe as a missing runtime.
		return runtimes, zeDevices
	}

	wslRuntimeMu.Lock()
	wslRuntimeCache = wslRuntimeProbeCache{
		at:        now,
		caps:      append([]RuntimeCapability(nil), runtimes...),
		zeDevices: append([]zeDeviceIdentity(nil), zeDevices...),
	}
	wslRuntimeMu.Unlock()
	return runtimes, zeDevices
}

func probeWSLIntel(ctx context.Context) ([]Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	adapters, err := enumerateWSLDXCoreAdapters()
	if err != nil {
		return nil, err
	}
	runtimes, zeDevices := probeWSLRuntimeCapabilities(ctx)
	adapters = reorderWSLIntelAdapters(adapters, zeDevices)
	return buildWSLIntelDevices(adapters, runtimes, HostMemory()), nil
}
