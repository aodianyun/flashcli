//go:build windows

package gpu

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

var (
	dxgiDLL             = syscall.NewLazyDLL("dxgi.dll")
	createDXGIFactory1  = dxgiDLL.NewProc("CreateDXGIFactory1")
	pdhDLL              = syscall.NewLazyDLL("pdh.dll")
	pdhOpenQueryW       = pdhDLL.NewProc("PdhOpenQueryW")
	pdhAddEnglishCntW   = pdhDLL.NewProc("PdhAddEnglishCounterW")
	pdhCollectQueryData = pdhDLL.NewProc("PdhCollectQueryData")
	pdhGetFormattedArrW = pdhDLL.NewProc("PdhGetFormattedCounterArrayW")
	pdhCloseQuery       = pdhDLL.NewProc("PdhCloseQuery")

	zeLoader         = syscall.NewLazyDLL("ze_loader.dll")
	zeInit           = zeLoader.NewProc("zeInit")
	zeDriverGet      = zeLoader.NewProc("zeDriverGet")
	zeDeviceGet      = zeLoader.NewProc("zeDeviceGet")
	zeDeviceGetProps = zeLoader.NewProc("zeDeviceGetProperties")
)

type dxgiGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var iidDXGIFactory1 = dxgiGUID{
	Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba,
	Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87},
}

type dxgiLUID struct {
	LowPart  uint32
	HighPart int32
}

// dxgiAdapterDesc1 mirrors DXGI_ADAPTER_DESC1. Field offsets match the
// Windows x64 ABI (verified by TestDXGIAdapterDescLayout on Windows).
type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuid           dxgiLUID
	Flags                 uint32
}

func comCall(obj uintptr, index int, args ...uintptr) (uintptr, int32) {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, obj)
	callArgs = append(callArgs, args...)
	r1, _, _ := syscall.SyscallN(fn, callArgs...)
	return r1, int32(r1)
}

func comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	_, _ = comCall(obj, 2)
}

func enumerateDXGIAdapters() ([]dxgiAdapterDesc1, error) {
	if err := dxgiDLL.Load(); err != nil {
		return nil, err
	}
	var factory uintptr
	hr, _, _ := createDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&iidDXGIFactory1)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(hr) < 0 || factory == 0 {
		return nil, fmt.Errorf("CreateDXGIFactory1: hr=0x%08x", uint32(hr))
	}
	defer comRelease(factory)
	var out []dxgiAdapterDesc1
	for i := uintptr(0); i < 64; i++ {
		var adapter uintptr
		r, hr := comCall(factory, 12, i, uintptr(unsafe.Pointer(&adapter)))
		_ = r
		if hr < 0 {
			break
		}
		if adapter == 0 {
			break
		}
		var desc dxgiAdapterDesc1
		_, dhr := comCall(adapter, 10, uintptr(unsafe.Pointer(&desc)))
		if dhr >= 0 {
			out = append(out, desc)
		}
		comRelease(adapter)
	}
	return out, nil
}

func utf16ToString(buf []uint16) string {
	if len(buf) == 0 {
		return ""
	}
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(buf[:n])
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	var chars []uint16
	for i := 0; i < 512; i++ {
		c := *(*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(p)) + uintptr(i)*2))
		if c == 0 {
			break
		}
		chars = append(chars, c)
	}
	return syscall.UTF16ToString(chars)
}

// windowsDriverVersion reads the display-class driver version matching the
// adapter description from the Windows registry. This avoids spawning a CIM or
// PowerShell probe just for a static driver version.
func windowsDriverVersion(adapterName string) string {
	const classKey = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, classKey, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return ""
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return ""
	}
	want := strings.TrimSpace(adapterName)
	fallback := ""
	for _, name := range names {
		sub, err := registry.OpenKey(k, name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		desc, _, _ := sub.GetStringValue("DriverDesc")
		ver, _, _ := sub.GetStringValue("DriverVersion")
		sub.Close()
		if ver == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(desc), want) {
			return ver
		}
		if fallback == "" && strings.Contains(strings.ToLower(desc), "intel") {
			fallback = ver
		}
	}
	return fallback
}

// Level Zero probe: zeInit + zeDriverGet + zeDeviceGet verifies that the
// Windows driver exposes a usable Level Zero runtime and enumerates its GPU
// devices so host ordering can align with the runtime-visible ordinals.
func probeLevelZero() (RuntimeCapability, []zeDeviceIdentity, bool) {
	if err := zeLoader.Load(); err != nil {
		return RuntimeCapability{}, nil, false
	}
	hr, _, _ := zeInit.Call(0)
	if int32(hr) != 0 {
		return RuntimeCapability{}, nil, false
	}
	var driverCount uint32
	hr, _, _ = zeDriverGet.Call(uintptr(unsafe.Pointer(&driverCount)), 0)
	if int32(hr) != 0 || driverCount == 0 {
		return RuntimeCapability{}, nil, false
	}
	if driverCount > 64 {
		driverCount = 64
	}
	drivers := make([]uintptr, driverCount)
	hr, _, _ = zeDriverGet.Call(
		uintptr(unsafe.Pointer(&driverCount)),
		uintptr(unsafe.Pointer(&drivers[0])),
	)
	if int32(hr) != 0 || driverCount == 0 {
		return RuntimeCapability{}, nil, false
	}
	var devices []zeDeviceIdentity
	for _, driver := range drivers[:driverCount] {
		if driver == 0 {
			continue
		}
		var deviceCount uint32
		hr, _, _ = zeDeviceGet.Call(driver, uintptr(unsafe.Pointer(&deviceCount)), 0)
		if int32(hr) != 0 || deviceCount == 0 {
			continue
		}
		if deviceCount > 64 {
			deviceCount = 64
		}
		handles := make([]uintptr, deviceCount)
		hr, _, _ = zeDeviceGet.Call(
			driver,
			uintptr(unsafe.Pointer(&deviceCount)),
			uintptr(unsafe.Pointer(&handles[0])),
		)
		if int32(hr) != 0 || deviceCount == 0 {
			continue
		}
		for _, handle := range handles[:deviceCount] {
			if id, ok := readWindowsZEDevice(handle); ok {
				devices = append(devices, id)
			}
		}
	}
	if len(devices) == 0 {
		return RuntimeCapability{}, nil, false
	}
	return RuntimeCapability{Name: "ze"}, devices, true
}

func readWindowsZEDevice(handle uintptr) (zeDeviceIdentity, bool) {
	for _, stype := range []uint32{0x00020006, 0x3} {
		buf := make([]byte, 512)
		binary.LittleEndian.PutUint32(buf[0:4], stype)
		hr, _, _ := zeDeviceGetProps.Call(
			handle,
			uintptr(unsafe.Pointer(&buf[0])),
		)
		if int32(hr) != 0 {
			continue
		}
		id, ok := parseZEDeviceProperties(buf)
		if !ok {
			return zeDeviceIdentity{}, false
		}
		if id.Type != 0 && id.Type != 1 {
			return zeDeviceIdentity{}, false
		}
		if id.VendorID == 0 {
			id.VendorID = 0x8086
		}
		return id, true
	}
	return zeDeviceIdentity{}, false
}

// reorderDXGIAdaptersByZE aligns native Windows adapter order with the Level
// Zero root-device order used by ZE_AFFINITY_MASK / ONEAPI_DEVICE_SELECTOR.
func reorderDXGIAdaptersByZE(adapters []dxgiAdapterDesc1, zeDevices []zeDeviceIdentity) []dxgiAdapterDesc1 {
	if len(adapters) == 0 || len(zeDevices) == 0 {
		return append([]dxgiAdapterDesc1(nil), adapters...)
	}
	used := make([]bool, len(adapters))
	out := make([]dxgiAdapterDesc1, 0, len(adapters))
	for _, zd := range zeDevices {
		if (zd.Type != 0 && zd.Type != 1) || (zd.VendorID != 0 && zd.VendorID != 0x8086) {
			continue
		}
		for i, a := range adapters {
			if used[i] || a.VendorID != 0x8086 || a.DeviceID != zd.DeviceID {
				continue
			}
			used[i] = true
			out = append(out, a)
			break
		}
	}
	for i, a := range adapters {
		if !used[i] {
			out = append(out, a)
		}
	}
	return out
}

const (
	pdhFmtLarge  = 0x00000400
	pdhFmtNoCap  = 0x00008000
	pdhMoreData  = 0x800007D2
	pdhCounterOK = 0x00000000
)

type pdhFmtCounterValue struct {
	CStatus uint32
	_       uint32
	Value   int64
}

type pdhFmtCounterValueItem struct {
	Name     *uint16
	FmtValue pdhFmtCounterValue
}

type pdhAdapterMemory struct {
	Shared    uint64
	Dedicated uint64
}

func pdhInstanceName(luid dxgiLUID) string {
	return fmt.Sprintf("luid_0x%08X_0x%08X_phys_0", uint32(luid.HighPart), luid.LowPart)
}

func parsePDHLuidName(name string) (dxgiLUID, bool) {
	// luid_0x<high>_0x<low>_phys_<n>
	var high, low uint32
	n, err := fmt.Sscanf(name, "luid_0x%x_0x%x_phys_", &high, &low)
	if err != nil || n != 2 {
		return dxgiLUID{}, false
	}
	return dxgiLUID{HighPart: int32(high), LowPart: low}, true
}

func collectPDHArray(query uintptr, counter uintptr) ([]pdhFmtCounterValueItem, error) {
	var size, count uint32
	hr, _, _ := pdhGetFormattedArrW.Call(
		counter,
		uintptr(pdhFmtLarge|pdhFmtNoCap),
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&count)),
		0,
	)
	if uint32(hr) != pdhMoreData && uint32(hr) != 0 {
		return nil, fmt.Errorf("PdhGetFormattedCounterArrayW size: 0x%08x", uint32(hr))
	}
	if size == 0 || count == 0 {
		return nil, nil
	}
	buf := make([]byte, size)
	hr, _, _ = pdhGetFormattedArrW.Call(
		counter,
		uintptr(pdhFmtLarge|pdhFmtNoCap),
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&buf[0])),
	)
	if int32(hr) != 0 {
		return nil, fmt.Errorf("PdhGetFormattedCounterArrayW data: 0x%08x", uint32(hr))
	}
	itemSize := unsafe.Sizeof(pdhFmtCounterValueItem{})
	items := make([]pdhFmtCounterValueItem, 0, count)
	for i := uint32(0); i < count; i++ {
		off := uintptr(i) * itemSize
		if off+itemSize > uintptr(len(buf)) {
			break
		}
		item := *(*pdhFmtCounterValueItem)(unsafe.Pointer(&buf[off]))
		items = append(items, item)
	}
	return items, nil
}

func probePDHAdapterMemory() (map[dxgiLUID]pdhAdapterMemory, error) {
	if err := pdhDLL.Load(); err != nil {
		return nil, err
	}
	var query uintptr
	hr, _, _ := pdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&query)))
	if int32(hr) != 0 || query == 0 {
		return nil, fmt.Errorf("PdhOpenQueryW: 0x%08x", uint32(hr))
	}
	defer pdhCloseQuery.Call(query)
	var sharedCounter, dedicatedCounter uintptr
	sharedPath, _ := syscall.UTF16PtrFromString(`\GPU Adapter Memory(*)\Shared Usage`)
	dedPath, _ := syscall.UTF16PtrFromString(`\GPU Adapter Memory(*)\Dedicated Usage`)
	if hr, _, _ = pdhAddEnglishCntW.Call(query, uintptr(unsafe.Pointer(sharedPath)), 0, uintptr(unsafe.Pointer(&sharedCounter))); int32(hr) != 0 {
		return nil, fmt.Errorf("PdhAddEnglishCounterW shared: 0x%08x", uint32(hr))
	}
	if hr, _, _ = pdhAddEnglishCntW.Call(query, uintptr(unsafe.Pointer(dedPath)), 0, uintptr(unsafe.Pointer(&dedicatedCounter))); int32(hr) != 0 {
		return nil, fmt.Errorf("PdhAddEnglishCounterW dedicated: 0x%08x", uint32(hr))
	}
	if hr, _, _ = pdhCollectQueryData.Call(query); int32(hr) != 0 {
		return nil, fmt.Errorf("PdhCollectQueryData: 0x%08x", uint32(hr))
	}
	sharedItems, err := collectPDHArray(query, sharedCounter)
	if err != nil {
		return nil, err
	}
	dedItems, err := collectPDHArray(query, dedicatedCounter)
	if err != nil {
		return nil, err
	}
	out := map[dxgiLUID]pdhAdapterMemory{}
	for _, item := range sharedItems {
		if item.Name == nil {
			continue
		}
		if luid, ok := parsePDHLuidName(utf16PtrToString(item.Name)); ok {
			m := out[luid]
			if item.FmtValue.CStatus == pdhCounterOK && item.FmtValue.Value > 0 {
				m.Shared = uint64(item.FmtValue.Value)
			}
			out[luid] = m
		}
	}
	for _, item := range dedItems {
		if item.Name == nil {
			continue
		}
		if luid, ok := parsePDHLuidName(utf16PtrToString(item.Name)); ok {
			m := out[luid]
			if item.FmtValue.CStatus == pdhCounterOK && item.FmtValue.Value > 0 {
				m.Dedicated = uint64(item.FmtValue.Value)
			}
			out[luid] = m
		}
	}
	return out, nil
}

// probeIntel returns Intel GPUs visible on native Windows. It uses DXGI for
// one-pass adapter enumeration, WDDM PDH counters for dynamic shared/dedicated
// memory usage, and the Level Zero loader for runtime capability discovery.
func probeIntel(ctx context.Context) ([]Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	adapters, err := enumerateDXGIAdapters()
	if err != nil {
		return nil, err
	}
	return probeIntelFromAdapters(ctx, adapters)
}

func probeIntelFromAdapters(ctx context.Context, adapters []dxgiAdapterDesc1) ([]Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hasIntel := false
	for _, a := range adapters {
		if a.VendorID == 0x8086 && a.Flags&2 == 0 {
			hasIntel = true
			break
		}
	}
	if !hasIntel {
		return nil, errors.New("intel: no Intel GPU detected")
	}
	runtimeCaps := []RuntimeCapability{}
	if cap, zeDevices, ok := probeLevelZero(); ok {
		runtimeCaps = append(runtimeCaps, cap)
		adapters = reorderDXGIAdaptersByZE(adapters, zeDevices)
	}
	usage, _ := probePDHAdapterMemory()
	hostMem := HostMemory()
	var out []Device
	for _, a := range adapters {
		if a.VendorID != 0x8086 || a.Flags&2 != 0 {
			continue
		}
		arch, integrated := IntelArchForDevice(a.DeviceID)
		// Device IDs not in the table: use memory layout to distinguish an
		// integrated shared-memory part from a discrete part without guessing
		// a specific architecture.
		if arch == IntelArchXe && a.DedicatedVideoMemory == 0 && a.SharedSystemMemory > 0 {
			integrated = true
		}
		mem := usage[a.AdapterLuid]
		total, used, free := effectiveIntelMemory(
			integrated,
			uint64(a.SharedSystemMemory), uint64(a.DedicatedVideoMemory),
			mem.Shared, mem.Dedicated, uint64(hostMem.Available),
		)
		form := "discrete"
		if integrated {
			form = "integrated"
		}
		name := utf16ToString(a.Description[:])
		runtimeTag := ""
		if len(runtimeCaps) > 0 {
			runtimeTag = runtimeCaps[0].Name
		}
		dev := Device{
			Index:               len(out),
			Name:                name,
			Vendor:              "intel",
			Kind:                "ze",
			Accel:               arch,
			RuntimeTag:          runtimeTag,
			FormFactor:          form,
			UnifiedMemory:       integrated,
			Runtimes:            runtimeCaps,
			MemoryTotal:         total,
			MemoryUsed:          used,
			MemoryFree:          free,
			DriverVersion:       windowsDriverVersion(name),
			memoryAuthoritative: total > 0,
		}
		out = append(out, dev)
	}
	if len(out) == 0 {
		return nil, errors.New("intel: no Intel GPU detected")
	}
	return out, nil
}

func probeIntelHost(ctx context.Context) ([]Device, error) {
	return probeIntel(ctx)
}
