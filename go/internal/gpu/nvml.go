//go:build !windows

package gpu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
)

type nvmlMemory struct {
	Total uint64
	Free  uint64
	Used  uint64
}

type nvmlUtilization struct {
	GPU    uint32
	Memory uint32
}

type nvmlClient struct {
	handle uintptr

	deviceGetCount         func(*uint32) int32
	deviceGetHandleByIndex func(uint32, *uintptr) int32
	deviceGetName          func(uintptr, *byte, uint32) int32
	deviceGetUUID          func(uintptr, *byte, uint32) int32
	deviceGetMemoryInfo    func(uintptr, *nvmlMemory) int32
	deviceGetComputeCap    func(uintptr, *int32, *int32) int32
	deviceGetUtilization   func(uintptr, *nvmlUtilization) int32
	deviceGetTemperature   func(uintptr, uint32, *uint32) int32
	deviceGetPowerUsage    func(uintptr, *uint32) int32
	deviceGetPowerLimit    func(uintptr, *uint32) int32
	deviceGetFanSpeed      func(uintptr, *uint32) int32
	deviceGetClockInfo     func(uintptr, uint32, *uint32) int32
	systemGetDriverVersion func(*byte, uint32) int32
	systemGetCudaVersion   func(*int32) int32
}

var (
	nvmlOnce   sync.Once
	nvmlLoaded *nvmlClient
	nvmlErr    error
)

func nvmlCandidates() []string {
	if env := strings.TrimSpace(os.Getenv("FLASHCLI_NVML_LIB")); env != "" {
		return []string{env}
	}
	if runtime.GOOS == "windows" {
		return []string{"nvml.dll", `C:\Windows\System32\nvml.dll`}
	}
	return []string{
		"libnvidia-ml.so.1",
		"/usr/lib/wsl/lib/libnvidia-ml.so.1",
		"/usr/lib/x86_64-linux-gnu/libnvidia-ml.so.1",
		"/usr/lib/aarch64-linux-gnu/libnvidia-ml.so.1",
	}
}

func registerNVML(fptr any, handle uintptr, name string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("resolve %s: %v", name, r)
		}
	}()
	purego.RegisterLibFunc(fptr, handle, name)
	return nil
}

func loadNVML() (*nvmlClient, error) {
	nvmlOnce.Do(func() {
		var lastErr error
		for _, path := range nvmlCandidates() {
			handle, err := purego.Dlopen(path, purego.RTLD_NOW)
			if err != nil {
				lastErr = err
				continue
			}
			c := &nvmlClient{handle: handle}
			var initFn func() int32
			if err := registerNVML(&initFn, handle, "nvmlInit_v2"); err != nil {
				if err2 := registerNVML(&initFn, handle, "nvmlInit"); err2 != nil {
					lastErr = err2
					_ = purego.Dlclose(handle)
					continue
				}
			}
			required := []struct {
				name string
				ptr  any
			}{
				{"nvmlDeviceGetCount_v2", &c.deviceGetCount},
				{"nvmlDeviceGetHandleByIndex_v2", &c.deviceGetHandleByIndex},
				{"nvmlDeviceGetName", &c.deviceGetName},
				{"nvmlDeviceGetUUID", &c.deviceGetUUID},
				{"nvmlDeviceGetMemoryInfo", &c.deviceGetMemoryInfo},
				{"nvmlDeviceGetCudaComputeCapability", &c.deviceGetComputeCap},
			}
			ok := true
			for _, item := range required {
				if err := registerNVML(item.ptr, handle, item.name); err != nil {
					lastErr = err
					ok = false
					break
				}
			}
			if !ok {
				_ = purego.Dlclose(handle)
				continue
			}
			// Optional telemetry/version symbols. Older drivers may not expose
			// all of them; the scheduler only requires memory information.
			optional := []struct {
				name string
				ptr  any
			}{
				{"nvmlDeviceGetUtilizationRates", &c.deviceGetUtilization},
				{"nvmlDeviceGetTemperature", &c.deviceGetTemperature},
				{"nvmlDeviceGetPowerUsage", &c.deviceGetPowerUsage},
				{"nvmlDeviceGetPowerManagementLimit", &c.deviceGetPowerLimit},
				{"nvmlDeviceGetFanSpeed", &c.deviceGetFanSpeed},
				{"nvmlDeviceGetClockInfo", &c.deviceGetClockInfo},
				{"nvmlSystemGetDriverVersion", &c.systemGetDriverVersion},
				{"nvmlSystemGetCudaDriverVersion_v2", &c.systemGetCudaVersion},
				{"nvmlSystemGetCudaDriverVersion", &c.systemGetCudaVersion},
			}
			for _, item := range optional {
				_ = registerNVML(item.ptr, handle, item.name)
			}
			if ret := initFn(); ret != 0 {
				lastErr = fmt.Errorf("nvmlInit failed: %d", ret)
				_ = purego.Dlclose(handle)
				continue
			}
			nvmlLoaded = c
			return
		}
		if lastErr == nil {
			lastErr = errors.New("nvml unavailable")
		}
		nvmlErr = lastErr
	})
	if nvmlLoaded == nil {
		return nil, nvmlErr
	}
	return nvmlLoaded, nil
}

func nvmlCString(buf []byte) string {
	if i := strings.IndexByte(string(buf), 0); i >= 0 {
		buf = buf[:i]
	}
	return strings.TrimSpace(string(buf))
}

func nvmlReadString(fn func(uintptr, *byte, uint32) int32, handle uintptr, size int) string {
	if fn == nil {
		return ""
	}
	buf := make([]byte, size)
	if ret := fn(handle, &buf[0], uint32(len(buf))); ret != 0 {
		return ""
	}
	return nvmlCString(buf)
}

func nvmlReadSystemString(fn func(*byte, uint32) int32, size int) string {
	if fn == nil {
		return ""
	}
	buf := make([]byte, size)
	if ret := fn(&buf[0], uint32(len(buf))); ret != 0 {
		return ""
	}
	return nvmlCString(buf)
}

func cudaTagFromNVMLVersion(version int32) string {
	if version <= 0 {
		return ""
	}
	major := int(version / 1000)
	minor := int((version % 1000) / 10)
	return cudaTagForMajorMinor(major, minor)
}

func cudaRawFromNVMLVersion(version int32) string {
	if version <= 0 {
		return ""
	}
	major := int(version / 1000)
	minor := int((version % 1000) / 10)
	if major <= 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d", major, minor)
}

func cudaTagForMajorMinor(major, minor int) string {
	switch {
	case major >= 13:
		return "130"
	case major == 12 && minor >= 8:
		return "128"
	case major == 12 && minor >= 4:
		return "124"
	case major == 12:
		return "120"
	default:
		return ""
	}
}

func probeNVMLStatic(ctx context.Context) ([]Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := loadNVML()
	if err != nil {
		return nil, err
	}
	var count uint32
	if ret := c.deviceGetCount(&count); ret != 0 {
		return nil, fmt.Errorf("nvmlDeviceGetCount: %d", ret)
	}
	if count == 0 {
		return nil, errors.New("nvml: no devices")
	}
	driver := nvmlReadSystemString(c.systemGetDriverVersion, 96)
	cudaTag, cudaRaw := "", ""
	if c.systemGetCudaVersion != nil {
		var v int32
		if c.systemGetCudaVersion(&v) == 0 {
			cudaTag = cudaTagFromNVMLVersion(v)
			cudaRaw = cudaRawFromNVMLVersion(v)
		}
	}
	devices := make([]Device, 0, count)
	for i := uint32(0); i < count; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var handle uintptr
		if ret := c.deviceGetHandleByIndex(i, &handle); ret != 0 {
			return nil, fmt.Errorf("nvmlDeviceGetHandleByIndex(%d): %d", i, ret)
		}
		name := nvmlReadString(c.deviceGetName, handle, 96)
		uuid := nvmlReadString(c.deviceGetUUID, handle, 96)
		var mem nvmlMemory
		unified := false
		if ret := c.deviceGetMemoryInfo(handle, &mem); ret != 0 {
			if !nvmlMemoryUnavailable(ret) {
				return nil, fmt.Errorf("nvmlDeviceGetMemoryInfo(%d): %d", i, ret)
			}
			// Unified-memory SoCs (GB10 and other UMA parts) have no dedicated
			// framebuffer for NVML to report. Keep the device and fill its
			// memory from the shared host pool in the dynamic pass.
			unified = true
			mem = nvmlMemory{}
		}
		ccMajor, ccMinor := int32(0), int32(0)
		if ret := c.deviceGetComputeCap(handle, &ccMajor, &ccMinor); ret != 0 {
			ccMajor, ccMinor = 0, 0
		}
		computeCap := ""
		accel := ""
		if ccMajor > 0 {
			computeCap = fmt.Sprintf("%d.%d", ccMajor, ccMinor)
			accel = fmt.Sprintf("%d%d", ccMajor, ccMinor)
		}
		devices = append(devices, Device{
			Index: int(i), Name: name, Vendor: "nvidia", Kind: "cuda",
			Accel: accel, RuntimeTag: cudaTag, CUDARaw: cudaRaw, ComputeCap: computeCap,
			UnifiedMemory: unified,
			DriverVersion: driver, MemoryTotal: int64(mem.Total),
			UUID: uuid, nvmlHandle: handle,
		})
	}
	return devices, nil
}

func probeNVMLDynamic(ctx context.Context, static []Device) ([]Device, error) {
	c, err := loadNVML()
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(static))
	for _, dev := range static {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if dev.nvmlHandle == 0 {
			return nil, errors.New("nvml: missing device handle")
		}
		outDev := dev
		if !dev.UnifiedMemory {
			var mem nvmlMemory
			if ret := c.deviceGetMemoryInfo(dev.nvmlHandle, &mem); ret != 0 {
				if !nvmlMemoryUnavailable(ret) {
					return nil, fmt.Errorf("nvmlDeviceGetMemoryInfo: %d", ret)
				}
				outDev.UnifiedMemory = true
			} else {
				outDev.MemoryTotal = int64(mem.Total)
				outDev.MemoryFree = int64(mem.Free)
				outDev.MemoryUsed = int64(mem.Used)
			}
		}
		if c.deviceGetUtilization != nil {
			var util nvmlUtilization
			if c.deviceGetUtilization(dev.nvmlHandle, &util) == 0 {
				g, m := int(util.GPU), int(util.Memory)
				outDev.UtilizationGPU = &g
				outDev.UtilizationMemory = &m
			}
		}
		if c.deviceGetTemperature != nil {
			var temp uint32
			if c.deviceGetTemperature(dev.nvmlHandle, 0, &temp) == 0 {
				v := int(temp)
				outDev.TemperatureC = &v
			}
		}
		if c.deviceGetPowerUsage != nil {
			var mw uint32
			if c.deviceGetPowerUsage(dev.nvmlHandle, &mw) == 0 {
				v := float64(mw) / 1000.0
				outDev.PowerDrawW = &v
			}
		}
		if c.deviceGetPowerLimit != nil {
			var mw uint32
			if c.deviceGetPowerLimit(dev.nvmlHandle, &mw) == 0 {
				v := float64(mw) / 1000.0
				outDev.PowerLimitW = &v
			}
		}
		if c.deviceGetFanSpeed != nil {
			var pct uint32
			if c.deviceGetFanSpeed(dev.nvmlHandle, &pct) == 0 {
				v := int(pct)
				outDev.FanSpeedPct = &v
			}
		}
		if c.deviceGetClockInfo != nil {
			var mhz uint32
			if c.deviceGetClockInfo(dev.nvmlHandle, 0, &mhz) == 0 {
				v := int(mhz)
				outDev.ClockGraphicsMHz = &v
			}
			if c.deviceGetClockInfo(dev.nvmlHandle, 2, &mhz) == 0 {
				v := int(mhz)
				outDev.ClockMemoryMHz = &v
			}
		}
		out = append(out, outDev)
	}
	return out, nil
}

// nvmlMemoryUnavailable reports whether an NVML memory call means "no dedicated
// memory exposed" (unified-memory SoC) rather than a broken device.
func nvmlMemoryUnavailable(ret int32) bool {
	return ret == 3 || ret == 12 // NVML_ERROR_NOT_SUPPORTED / FUNCTION_NOT_FOUND
}

// ProbeNVML returns a fresh NVIDIA device snapshot through NVML. It is exported
// for tests and diagnostics; normal callers use ProbeHost/Monitor so static
// metadata is cached and process fallback remains unified.
func ProbeNVML(ctx context.Context) ([]Device, error) {
	static, err := probeNVMLStatic(ctx)
	if err != nil {
		return nil, err
	}
	devices, err := probeNVMLDynamic(ctx, static)
	if err != nil {
		return nil, err
	}
	return fillUnifiedMemory(devices), nil
}
