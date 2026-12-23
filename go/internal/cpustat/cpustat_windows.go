//go:build windows

package cpustat

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	allProcessorGroups             = 0xFFFF
	relationProcessorCore          = 0
	systemProcessorPerformanceInfo = 8
	statusInfoLengthMismatch       = uintptr(0xC0000004)
)

var (
	kernel32                         = syscall.NewLazyDLL("kernel32.dll")
	ntdll                            = syscall.NewLazyDLL("ntdll.dll")
	getSystemTimes                   = kernel32.NewProc("GetSystemTimes")
	getActiveProcessorCount          = kernel32.NewProc("GetActiveProcessorCount")
	getLogicalProcessorInformationEx = kernel32.NewProc("GetLogicalProcessorInformationEx")
	ntQuerySystemInformation         = ntdll.NewProc("NtQuerySystemInformation")
)

type processorPerformanceInfo struct {
	IdleTime       int64
	KernelTime     int64
	UserTime       int64
	DpcTime        int64
	InterruptTime  int64
	InterruptCount uint32
}

var (
	staticMu     sync.Mutex
	staticCached StaticInfo
	staticReady  bool
)

var (
	modelMu     sync.Mutex
	modelCached string
)

// modelFor uses the same PROCESSOR_IDENTIFIER string as the Windows CPU-only
// device-identity input. PowerShell supplies a name only when the environment
// variable is missing; the fallback result is cached for repeated polls.
func modelFor(ctx context.Context) string {
	if model := strings.TrimSpace(os.Getenv("PROCESSOR_IDENTIFIER")); model != "" {
		return model
	}
	modelMu.Lock()
	defer modelMu.Unlock()
	if modelCached == "" {
		probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		out, err := exec.CommandContext(probeCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			"(Get-CimInstance Win32_Processor).Name").Output()
		cancel()
		if err == nil {
			modelCached = strings.TrimSpace(string(out))
		}
	}
	return modelCached
}

// logicalCPUCount asks Windows for every active logical processor, not just
// the current process affinity mask.
func logicalCPUCount() int {
	if r1, _, _ := getActiveProcessorCount.Call(allProcessorGroups); r1 > 0 {
		return int(r1)
	}
	return runtime.NumCPU()
}

// physicalCoreCount counts RelationProcessorCore records from
// GetLogicalProcessorInformationEx. The records have a variable-length layout:
// DWORD Relationship, DWORD Size, then the relationship payload.
func physicalCoreCount(logical int) int {
	var needed uint32
	r1, _, _ := getLogicalProcessorInformationEx.Call(
		relationProcessorCore, 0, uintptr(unsafe.Pointer(&needed)))
	if r1 != 0 || needed == 0 {
		return logical
	}
	buf := make([]byte, needed)
	r1, _, _ = getLogicalProcessorInformationEx.Call(
		relationProcessorCore, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&needed)))
	if r1 == 0 {
		return logical
	}
	cores := 0
	for off := 0; off+8 <= len(buf) && off+8 <= int(needed); {
		relationship := binary.LittleEndian.Uint32(buf[off:])
		size := int(binary.LittleEndian.Uint32(buf[off+4:]))
		if size < 8 || off+size > len(buf) {
			break
		}
		if relationship == relationProcessorCore {
			cores++
		}
		off += size
	}
	if cores > 0 {
		return cores
	}
	return logical
}

// nominalMHz reads the processor's nominal clock from the Windows CPU registry
// key. Linux reports the average current cpu MHz in /proc/cpuinfo; the unified
// field exposes the nominal static frequency on Windows.
func nominalMHz() float64 {
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE,
		syscall.StringToUTF16Ptr(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`),
		0, syscall.KEY_READ, &key); err != nil {
		return 0
	}
	defer syscall.RegCloseKey(key)
	var mhz uint32
	var typ uint32
	size := uint32(unsafe.Sizeof(mhz))
	if err := syscall.RegQueryValueEx(key, syscall.StringToUTF16Ptr("~MHz"), nil, &typ,
		(*byte)(unsafe.Pointer(&mhz)), &size); err != nil {
		return 0
	}
	return float64(mhz)
}

func staticInfo(ctx context.Context) StaticInfo {
	staticMu.Lock()
	defer staticMu.Unlock()
	if staticReady {
		return staticCached
	}
	model := modelFor(ctx)
	threads := logicalCPUCount()
	staticCached = StaticInfo{
		Model:         model,
		Threads:       threads,
		PhysicalCores: physicalCoreCount(threads),
		MHz:           nominalMHz(),
	}
	// Cache a complete reading; an unavailable model is retried on a later call.
	staticReady = model != ""
	return staticCached
}

func filetimeValue(ft syscall.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

// aggregateCounters is the GetSystemTimes fallback when per-processor
// performance information is unavailable.
func aggregateCounters() ([]Counter, error) {
	var idle, kernel, user syscall.Filetime
	r1, _, callErr := getSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("GetSystemTimes: %w", callErr)
	}
	// Kernel time includes idle time; user time does not.
	return []Counter{{Total: filetimeValue(kernel) + filetimeValue(user), Idle: filetimeValue(idle)}}, nil
}

// processorCounters calls NtQuerySystemInformation(SystemProcessorPerformance
// Information) to obtain one cumulative counter pair per logical processor.
func processorCounters() ([]Counter, error) {
	count := logicalCPUCount()
	if count < 1 {
		return aggregateCounters()
	}
	entrySize := int(unsafe.Sizeof(processorPerformanceInfo{}))
	buf := make([]byte, count*entrySize)
	var returned uint32
	status, _, _ := ntQuerySystemInformation.Call(
		systemProcessorPerformanceInfo,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&returned)),
	)
	if status == statusInfoLengthMismatch && returned > 0 {
		buf = make([]byte, returned)
		status, _, _ = ntQuerySystemInformation.Call(
			systemProcessorPerformanceInfo,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(unsafe.Pointer(&returned)),
		)
	}
	if status != 0 {
		return aggregateCounters()
	}
	n := int(returned) / entrySize
	if n <= 0 {
		n = len(buf) / entrySize
	}
	if n > len(buf)/entrySize {
		n = len(buf) / entrySize
	}
	// Keep the shared contract identical to Linux /proc/stat: index 0 is the
	// aggregate CPU, followed by one entry per logical processor.
	out := make([]Counter, 0, n+1)
	var aggregate Counter
	for i := 0; i < n; i++ {
		off := i * entrySize
		if off+24 > len(buf) {
			break
		}
		idle := binary.LittleEndian.Uint64(buf[off:])
		kernel := binary.LittleEndian.Uint64(buf[off+8:])
		user := binary.LittleEndian.Uint64(buf[off+16:])
		// Kernel time includes idle time.
		c := Counter{Total: kernel + user, Idle: idle}
		aggregate.Total += c.Total
		aggregate.Idle += c.Idle
		out = append(out, c)
	}
	if len(out) == 0 {
		return aggregateCounters()
	}
	return append([]Counter{aggregate}, out...), nil
}

var (
	loadMu    sync.Mutex
	loadReady bool
	loadLast  uint64
	loadIdle  uint64
	loadAt    time.Time
	load1     float64
	load5     float64
	load15    float64
)

func observeLoad(cur []Counter) {
	if len(cur) == 0 {
		return
	}
	now := time.Now()
	total, idle := cur[0].Total, cur[0].Idle
	loadMu.Lock()
	defer loadMu.Unlock()
	if !loadReady {
		// Initialize from the boot-time average so the first snapshot is
		// meaningful without waiting a full minute.
		if total > 0 {
			busy := float64(total-idle) / float64(total)
			if busy < 0 {
				busy = 0
			}
			value := busy * float64(logicalCPUCount())
			load1, load5, load15 = value, value, value
		}
		loadReady = true
		loadLast, loadIdle, loadAt = total, idle, now
		return
	}
	dt := now.Sub(loadAt).Seconds()
	load1, load5, load15 = nextLoadAvg(
		Counter{Total: loadLast, Idle: loadIdle},
		Counter{Total: total, Idle: idle},
		dt, logicalCPUCount(), load1, load5, load15,
	)
	loadLast, loadIdle, loadAt = total, idle, now
}

func counters() ([]Counter, error) {
	cur, err := processorCounters()
	if err != nil {
		return nil, err
	}
	observeLoad(cur)
	return cur, nil
}

func loadAvg() (float64, float64, float64) {
	loadMu.Lock()
	defer loadMu.Unlock()
	return load1, load5, load15
}

func cgroupCPUCores() float64 { return 0 }
