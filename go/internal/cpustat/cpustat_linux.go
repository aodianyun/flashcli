//go:build linux

package cpustat

import (
	"context"
	"os"
	"strconv"
	"strings"
)

func staticInfo(context.Context) StaticInfo {
	blob, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return StaticInfo{}
	}
	return parseCPUInfo(string(blob))
}

// parseCPUInfo normalizes /proc/cpuinfo. Physical cores are counted from unique
// (physical id, core id) pairs so multi-socket hosts report all packages;
// cpu cores alone is only the per-socket count.
func parseCPUInfo(blob string) StaticInfo {
	var out StaticInfo
	var mhzSum float64
	var mhzN int
	sockets := map[string]struct{}{}
	cores := map[string]struct{}{}
	coresPerSocket := 0
	block := map[string]string{}
	flush := func() {
		if len(block) == 0 {
			return
		}
		physical := strings.TrimSpace(block["physical id"])
		core := strings.TrimSpace(block["core id"])
		if physical != "" {
			sockets[physical] = struct{}{}
			if core != "" {
				cores[physical+"\x00"+core] = struct{}{}
			}
		}
		if raw := strings.TrimSpace(block["cpu cores"]); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v > coresPerSocket {
				coresPerSocket = v
			}
		}
		block = map[string]string{}
	}
	for _, line := range strings.Split(blob, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "processor":
			flush()
			out.Threads++
			block[key] = value
		case "model name":
			if out.Model == "" {
				out.Model = value
			}
		case "cpu MHz":
			if v, err := strconv.ParseFloat(value, 64); err == nil {
				mhzSum += v
				mhzN++
			}
		case "physical id", "core id", "cpu cores":
			block[key] = value
		}
	}
	flush()
	if mhzN > 0 {
		out.MHz = mhzSum / float64(mhzN)
	}
	switch {
	case len(cores) > 0:
		out.PhysicalCores = len(cores)
	case coresPerSocket > 0:
		socketCount := len(sockets)
		if socketCount == 0 {
			socketCount = 1
		}
		out.PhysicalCores = coresPerSocket * socketCount
	default:
		out.PhysicalCores = out.Threads
	}
	return out
}

func counters() ([]Counter, error) {
	blob, err := os.ReadFile("/proc/stat")
	if err != nil {
		return nil, err
	}
	var out []Counter
	for _, line := range strings.Split(string(blob), "\n") {
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		var total, idle uint64
		for i, raw := range fields[1:] {
			// guest/guest_nice are already included in user/nice; summing
			// them again would inflate Total and under-report usage.
			if i >= 8 {
				break
			}
			v, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				continue
			}
			total += v
			if i == 3 || i == 4 { // idle, iowait
				idle += v
			}
		}
		out = append(out, Counter{Total: total, Idle: idle})
	}
	return out, nil
}

func loadAvg() (float64, float64, float64) {
	blob, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0
	}
	fields := strings.Fields(string(blob))
	values := [3]float64{}
	for i := 0; i < len(values) && i < len(fields); i++ {
		values[i], _ = strconv.ParseFloat(fields[i], 64)
	}
	return values[0], values[1], values[2]
}

func cgroupCPUCores() float64 {
	if blob, err := os.ReadFile("/sys/fs/cgroup/cpu.max"); err == nil {
		fields := strings.Fields(string(blob))
		if len(fields) >= 2 && fields[0] != "max" {
			quota, err1 := strconv.ParseFloat(fields[0], 64)
			period, err2 := strconv.ParseFloat(fields[1], 64)
			if err1 == nil && err2 == nil && quota > 0 && period > 0 {
				return quota / period
			}
		}
		return 0
	}
	quota, err1 := readInt64File("/sys/fs/cgroup/cpu/cpu.cfs_quota_us")
	period, err2 := readInt64File("/sys/fs/cgroup/cpu/cpu.cfs_period_us")
	if err1 == nil && err2 == nil && quota > 0 && period > 0 {
		return float64(quota) / float64(period)
	}
	return 0
}

func readInt64File(path string) (int64, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(blob)), 10, 64)
}
