//go:build !linux && !windows

package cpustat

import "context"

// Platforms without a CPU adapter expose the stable empty contract.
func staticInfo(context.Context) StaticInfo { return StaticInfo{} }
func counters() ([]Counter, error)          { return nil, nil }
func loadAvg() (float64, float64, float64)  { return 0, 0, 0 }
func cgroupCPUCores() float64               { return 0 }
