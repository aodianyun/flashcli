package gpu

import (
	"os"
	"strconv"
	"strings"
)

// MemorySnapshot is the authoritative host/shared memory snapshot. Unified-memory
// accelerators (integrated SoCs such as NVIDIA GB10/Grace-Blackwell, AMD APUs,
// and other shared-memory parts) and the CPU/RAM view are two consumers of the
// same physical pool, so both read this snapshot instead of probing vendor or
// proc files separately.
type MemorySnapshot struct {
	Total       int64
	Available   int64
	Used        int64
	SwapTotal   int64
	SwapFree    int64
	CgroupLimit int64
	CgroupUsed  int64
}

func hostMemoryAt(meminfoPath, cgroupRoot string) MemorySnapshot {
	raw := parseProcMemInfo(readFileString(meminfoPath))
	limit, used := readCgroupMemoryAt(cgroupRoot)
	return combineHostMemory(raw, limit, used)
}

type procMemInfo struct {
	Total     int64
	Available int64
	SwapTotal int64
	SwapFree  int64
}

func readFileString(path string) string {
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(blob)
}

func parseProcMemInfo(blob string) procMemInfo {
	var out procMemInfo
	for _, line := range strings.Split(blob, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		v *= 1024 // /proc/meminfo reports kB
		switch fields[0] {
		case "MemTotal:":
			out.Total = v
		case "MemAvailable:":
			out.Available = v
		case "SwapTotal:":
			out.SwapTotal = v
		case "SwapFree:":
			out.SwapFree = v
		}
	}
	return out
}

func combineHostMemory(raw procMemInfo, cgLimit, cgUsed int64) MemorySnapshot {
	total := raw.Total
	available := raw.Available
	if cgLimit > 0 && (total == 0 || cgLimit < total) {
		total = cgLimit
	}
	if cgLimit > 0 {
		cgFree := cgLimit - cgUsed
		if cgFree < 0 {
			cgFree = 0
		}
		if available == 0 || cgFree < available {
			available = cgFree
		}
	}
	if total > 0 && available > total {
		available = total
	}
	if available < 0 {
		available = 0
	}
	used := total - available
	if used < 0 {
		used = 0
	}
	return MemorySnapshot{
		Total:       total,
		Available:   available,
		Used:        used,
		SwapTotal:   raw.SwapTotal,
		SwapFree:    raw.SwapFree,
		CgroupLimit: cgLimit,
		CgroupUsed:  cgUsed,
	}
}

// combineWindowsMemory normalizes GlobalMemoryStatusEx fields. Windows reports
// the commit limit (physical + page file) as TotalPageFile/AvailPageFile, so
// the page-file portion is the total/available pair beyond physical memory.
func combineWindowsMemory(totalPhys, availPhys, totalPage, availPage uint64) MemorySnapshot {
	total := int64(totalPhys)
	available := int64(availPhys)
	if available > total {
		available = total
	}
	var swapTotal, swapFree int64
	if totalPage > totalPhys {
		swapTotal = int64(totalPage - totalPhys)
	}
	if availPage > availPhys {
		swapFree = int64(availPage - availPhys)
	}
	if swapFree > swapTotal {
		swapFree = swapTotal
	}
	return MemorySnapshot{
		Total:     total,
		Available: available,
		Used:      total - available,
		SwapTotal: swapTotal,
		SwapFree:  swapFree,
	}
}

func readCgroupMemoryAt(root string) (limit, used int64) {
	v2Limit, err := os.ReadFile(root + "/memory.max")
	if err == nil {
		raw := strings.TrimSpace(string(v2Limit))
		if raw != "" && raw != "max" {
			limit, _ = strconv.ParseInt(raw, 10, 64)
		}
		if blob, err := os.ReadFile(root + "/memory.current"); err == nil {
			used, _ = strconv.ParseInt(strings.TrimSpace(string(blob)), 10, 64)
		}
		return normalizeCgroupLimit(limit), used
	}
	if blob, err := os.ReadFile(root + "/memory/memory.limit_in_bytes"); err == nil {
		limit, _ = strconv.ParseInt(strings.TrimSpace(string(blob)), 10, 64)
	}
	if blob, err := os.ReadFile(root + "/memory/memory.usage_in_bytes"); err == nil {
		used, _ = strconv.ParseInt(strings.TrimSpace(string(blob)), 10, 64)
	}
	return normalizeCgroupLimit(limit), used
}

func normalizeCgroupLimit(v int64) int64 {
	if v <= 0 || v >= 1<<60 {
		return 0
	}
	return v
}
