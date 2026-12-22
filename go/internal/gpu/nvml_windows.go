//go:build windows

package gpu

import (
	"context"
	"errors"
)

// Native Windows execution uses the shared nvidia-smi fallback for GPU
// probing; in-process NVML is not available in this build. Keep the shared
// Monitor buildable and report the unavailable probe to its caller.
func probeNVMLStatic(context.Context) ([]Device, error) {
	return nil, errors.New("NVML probe unavailable on Windows-native builds")
}

func probeNVMLDynamic(context.Context, []Device) ([]Device, error) {
	return nil, errors.New("NVML probe unavailable on Windows-native builds")
}

// ProbeNVML is unavailable on Windows-native builds.
func ProbeNVML(context.Context) ([]Device, error) {
	return nil, errors.New("NVML probe unavailable on Windows-native builds")
}
