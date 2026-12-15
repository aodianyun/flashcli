//go:build windows

package gpu

import (
	"context"
	"errors"
)

// Windows-native execution is out of scope for the flashserver GPU host (the
// Windows installer ships the Linux server for WSL). Keep the shared Monitor
// buildable and let it use the nvidia-smi fallback on Windows.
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
