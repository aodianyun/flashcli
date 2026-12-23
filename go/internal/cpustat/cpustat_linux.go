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
	var out StaticInfo
	var mhzSum float64
	var mhzN int
	for _, line := range strings.Split(string(blob), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "model name":
			if out.Model == "" {
				out.Model = value
			}
		case "processor":
			out.Threads++
		case "cpu cores":
			if out.PhysicalCores == 0 {
				if v, err := strconv.Atoi(value); err == nil {
					out.PhysicalCores = v
				}
			}
		case "cpu MHz":
			if v, err := strconv.ParseFloat(value, 64); err == nil {
				mhzSum += v
				mhzN++
			}
		}
	}
	if mhzN > 0 {
		out.MHz = mhzSum / float64(mhzN)
	}
	if out.PhysicalCores == 0 {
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
