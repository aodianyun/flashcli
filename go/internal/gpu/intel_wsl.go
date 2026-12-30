package gpu

import (
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
)

// wslIntelAdapter is one Intel adapter enumerated inside a Windows+WSL guest
// through DXCore/D3DKMT (libdxcore.so). It mirrors the fields the native
// Windows Intel adapter reads from DXGI and WDDM so both hosts share the same
// architecture token and memory semantics.
type wslIntelAdapter struct {
	Name                  string
	VendorID              uint32
	DeviceID              uint32
	DedicatedVideoMemory  uint64
	DedicatedSystemMemory uint64
	SharedSystemMemory    uint64
	Integrated            bool
	IsHardware            bool
	DriverVersion         string
	// SharedUsage and DedicatedUsage come from the DXCore memory-budget state.
	// They are usage counters, not additional memory totals.
	SharedUsage    uint64
	DedicatedUsage uint64
}

// zeDeviceIdentity is the subset of Level Zero device properties needed to
// align host device order with the runtime-visible ordinals used by
// ZE_AFFINITY_MASK and ONEAPI_DEVICE_SELECTOR.
type zeDeviceIdentity struct {
	Type     uint32
	VendorID uint32
	DeviceID uint32
	Name     string
}

// parseWSLDXCoreDriverVersion decodes DXCoreAdapterProperty::DriverVersion.
// libdxcore.so stores the four version components in little-endian order:
// revision, build, minor, major.
func parseWSLDXCoreDriverVersion(raw []byte) string {
	if len(raw) < 8 {
		return ""
	}
	parts := [4]uint16{
		binary.LittleEndian.Uint16(raw[0:2]),
		binary.LittleEndian.Uint16(raw[2:4]),
		binary.LittleEndian.Uint16(raw[4:6]),
		binary.LittleEndian.Uint16(raw[6:8]),
	}
	return fmt.Sprintf("%d.%d.%d.%d", parts[3], parts[2], parts[1], parts[0])
}

// decodeWSLDXCoreString decodes an adapter property description. WSL exposes
// the description as NUL-terminated UTF-8/ASCII bytes, but accept UTF-16LE
// too so a future bridge change degrades safely.
func decodeWSLDXCoreString(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if len(raw) >= 4 && len(raw)%2 == 0 && raw[1] == 0 && raw[3] == 0 && raw[0] != 0 {
		units := make([]uint16, 0, len(raw)/2)
		for i := 0; i+1 < len(raw); i += 2 {
			u := binary.LittleEndian.Uint16(raw[i : i+2])
			if u == 0 {
				break
			}
			units = append(units, u)
		}
		return strings.TrimSpace(string(utf16.Decode(units)))
	}
	if i := strings.IndexByte(string(raw), 0); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(string(raw))
}

// reorderWSLIntelAdapters aligns the DXCore adapter order with the Level Zero
// root-device order when the runtime is available. Matching is by PCI device
// ID; unmatched adapters retain their DXCore order after the matched ones.
func reorderWSLIntelAdapters(adapters []wslIntelAdapter, zeDevices []zeDeviceIdentity) []wslIntelAdapter {
	if len(adapters) == 0 || len(zeDevices) == 0 {
		return append([]wslIntelAdapter(nil), adapters...)
	}
	used := make([]bool, len(adapters))
	out := make([]wslIntelAdapter, 0, len(adapters))
	for _, zd := range zeDevices {
		if (zd.Type != 0 && zd.Type != 1) || (zd.VendorID != 0 && zd.VendorID != 0x8086) {
			continue
		}
		for i, a := range adapters {
			if used[i] || a.DeviceID != zd.DeviceID {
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

// buildWSLIntelDevices converts enumerated WSL adapters into the unified GPU
// device model. It uses the shared Intel architecture table and memory
// calculation; free memory is additionally capped by the WSL guest's
// currently available memory (HostMemory).
func buildWSLIntelDevices(adapters []wslIntelAdapter, runtimes []RuntimeCapability, hostMem MemorySnapshot) []Device {
	if len(adapters) == 0 {
		return nil
	}
	primary := ""
	if len(runtimes) > 0 {
		primary = strings.ToLower(strings.TrimSpace(runtimes[0].Name))
	}
	// Keep the canonical Intel primary device path kind; the capability set
	// carries whether ze and/or sycl are actually available.
	kind := "ze"
	out := make([]Device, 0, len(adapters))
	for _, a := range adapters {
		if a.VendorID != 0 && a.VendorID != 0x8086 {
			continue
		}
		arch, integrated := IntelArchForDevice(a.DeviceID)
		if arch == IntelArchXe && a.Integrated {
			integrated = true
		}
		if arch == IntelArchXe && a.DedicatedVideoMemory == 0 && a.SharedSystemMemory > 0 {
			integrated = true
		}
		total, used, free := effectiveIntelMemory(
			integrated,
			a.SharedSystemMemory, a.DedicatedVideoMemory,
			a.SharedUsage, a.DedicatedUsage,
			uint64(maxInt64(hostMem.Available, 0)),
		)
		form := "discrete"
		if integrated {
			form = "integrated"
		}
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = fmt.Sprintf("Intel GPU (0x%04X)", a.DeviceID)
		}
		out = append(out, Device{
			Index:               len(out),
			Name:                name,
			Vendor:              "intel",
			Kind:                kind,
			Accel:               arch,
			RuntimeTag:          primary,
			FormFactor:          form,
			UnifiedMemory:       integrated,
			Runtimes:            append([]RuntimeCapability(nil), runtimes...),
			MemoryTotal:         total,
			MemoryUsed:          used,
			MemoryFree:          free,
			DriverVersion:       a.DriverVersion,
			memoryAuthoritative: total > 0,
		})
	}
	return out
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

var syclLevelZeroLine = regexp.MustCompile(`^\[level_zero(?::gpu)?(?::\d+)?\]`)

// parseSYCLDevices counts the Level Zero GPU devices reported by sycl-ls.
// sycl-ls output lines vary across oneAPI releases:
//
//	[level_zero:gpu] Intel(R) oneAPI Unified Runtime over Level-Zero, Intel(R) Graphics [0x4682] 12.2.0 [1.6.31294+20]
//	[level_zero:gpu][level_zero:0] Intel(R) OpenCL Graphics, Intel(R) UHD Graphics 730 [1.3.30049]
//	[level_zero:0] Intel(R) OpenCL Graphics, Intel(R) UHD Graphics 730 [1.3.29735]
//
// Non-Level Zero devices (CPU/OpenCL) are ignored.
func parseSYCLDevices(output string) []string {
	var out []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "[level_zero:cpu]") || strings.Contains(line, "[level_zero:fpga]") {
			continue
		}
		if strings.HasPrefix(line, "[level_zero:gpu]") || syclLevelZeroLine.MatchString(line) {
			out = append(out, line)
		}
	}
	return out
}

// normalizeSYCLRuntimeVersion converts an Intel oneAPI Debian package version
// (for example 2026.3.1-677) into the dotted runtime capability version.
func normalizeSYCLRuntimeVersion(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if idx := strings.IndexAny(raw, "-+~"); idx >= 0 {
		raw = raw[:idx]
	}
	parts := strings.Split(raw, ".")
	var out []string
	for _, p := range parts {
		if p == "" {
			break
		}
		allDigits := true
		for _, r := range p {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if !allDigits {
			break
		}
		out = append(out, p)
		if len(out) == 3 {
			break
		}
	}
	return strings.Join(out, ".")
}

// withEnvOverride returns env with key replaced by value, removing duplicate
// inherited entries so the probe sees a deterministic runtime selector.
func withEnvOverride(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			continue
		}
		out = append(out, item)
	}
	return append(out, prefix+value)
}

// parseZEDeviceProperties reads the stable leading fields of
// ze_device_properties_t (stype = ZE_STRUCTURE_TYPE_DEVICE_PROPERTIES_1_2).
// purego cannot pass C structs by value on Linux, so the native adapter fills
// an opaque buffer and this helper decodes the documented x86_64 layout.
func parseZEDeviceProperties(raw []byte) (zeDeviceIdentity, bool) {
	if len(raw) < 368 {
		return zeDeviceIdentity{}, false
	}
	// offsets: type@16, vendorId@20, deviceId@24, uuid@96[16], name@112[256]
	id := zeDeviceIdentity{
		Type:     binary.LittleEndian.Uint32(raw[16:20]),
		VendorID: binary.LittleEndian.Uint32(raw[20:24]),
		DeviceID: binary.LittleEndian.Uint32(raw[24:28]),
	}
	nameBytes := raw[112:368]
	if i := strings.IndexByte(string(nameBytes), 0); i >= 0 {
		nameBytes = nameBytes[:i]
	}
	id.Name = strings.TrimSpace(string(nameBytes))
	return id, true
}
