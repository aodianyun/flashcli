//go:build !windows

package gpu

import "context"

// probeHostFallback probes vendor runtimes only after the NVIDIA/AMD checks
// fail; native Windows routes from one DXGI enumeration instead.
func probeHostFallback(ctx context.Context) ([]Device, error) {
	devices, err := Probe(ctx)
	if err == nil {
		return devices, nil
	}
	if devices, amdErr := ProbeAMD(ctx); amdErr == nil {
		return devices, nil
	}
	if devices, intelErr := probeIntelHost(ctx); intelErr == nil {
		return devices, nil
	}
	return nil, err
}
