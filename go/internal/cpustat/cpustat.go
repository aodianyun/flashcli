// Package cpustat is the single cross-platform source of host CPU facts.
//
// Adapters behind build tags normalize /proc and Win32 data into the small
// structures below. Device identity, scheduler inventory, and the local
// console all consume this package instead of reading OS files themselves.
package cpustat

import (
	"context"
	"math"
)

// StaticInfo is the slow-changing CPU description used for identity and UI.
type StaticInfo struct {
	Model         string
	Threads       int
	PhysicalCores int
	MHz           float64
}

// Counter is one cumulative CPU time sample. Index 0 is the aggregate CPU;
// remaining entries are per-core samples when the adapter exposes them.
type Counter struct {
	Total uint64
	Idle  uint64
}

// UsageBetween converts two cumulative samples into overall and per-core
// percentages. A length mismatch means the core layout changed: no sample.
func UsageBetween(prev, cur []Counter) (float64, []float64) {
	usageOf := func(a, b Counter) float64 {
		if b.Total <= a.Total {
			return 0
		}
		total := b.Total - a.Total
		var idle uint64
		if b.Idle > a.Idle {
			idle = b.Idle - a.Idle
		}
		if idle > total {
			idle = total
		}
		return float64(total-idle) / float64(total) * 100
	}
	if len(cur) == 0 || len(prev) != len(cur) {
		return 0, nil
	}
	perCore := make([]float64, 0, len(cur)-1)
	for i := 1; i < len(cur); i++ {
		perCore = append(perCore, usageOf(prev[i], cur[i]))
	}
	return usageOf(prev[0], cur[0]), perCore
}

// Static returns the CPU description for the current host.
func Static(ctx context.Context) StaticInfo { return staticInfo(ctx) }

// Model returns the CPU model used as a stable device-identity input.
func Model(ctx context.Context) string { return Static(ctx).Model }

// Counters returns fresh cumulative CPU time samples for the current host.
func Counters() ([]Counter, error) { return counters() }

// LoadAvg returns the 1/5/15 minute load averages. Linux reads /proc/loadavg;
// Windows has no native counter and reports an EWMA of busy logical processors
// on the same scale; other platforms return zeros through the same contract.
func LoadAvg() (float64, float64, float64) { return loadAvg() }

// CgroupCPUCores returns the Linux cgroup CPU quota in whole-core units.
// Native hosts without container CPU limits return zero.
func CgroupCPUCores() float64 { return cgroupCPUCores() }

// nextLoadAvg advances the 1/5/15-minute exponential moving averages from an
// interval's busy logical processors. Windows has no native Unix load-average
// counter; this keeps the same scale (roughly busy cores) and smoothing.
func nextLoadAvg(prev, cur Counter, dt float64, cpus int, one, five, fifteen float64) (float64, float64, float64) {
	if cur.Total <= prev.Total || dt <= 0 || cpus <= 0 {
		return one, five, fifteen
	}
	total := float64(cur.Total - prev.Total)
	var idle uint64
	if cur.Idle > prev.Idle {
		idle = cur.Idle - prev.Idle
	}
	busy := (total - float64(idle)) / total
	if busy < 0 {
		busy = 0
	}
	instant := busy * float64(cpus)
	one += (instant - one) * (1 - math.Exp(-dt/60))
	five += (instant - five) * (1 - math.Exp(-dt/300))
	fifteen += (instant - fifteen) * (1 - math.Exp(-dt/900))
	return one, five, fifteen
}
