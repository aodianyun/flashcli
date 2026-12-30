//go:build windows

package gpu

import (
	"context"
	"errors"
)

// probeHostFallback performs one OS-native DXGI enumeration and routes to only
// the detected vendor probes (NVIDIA vendor 0x10DE, Intel vendor 0x8086).
// Microsoft Basic Render Driver (0x1414) and software adapters are ignored.
func probeHostFallback(ctx context.Context) ([]Device, error) {
	adapters, enumErr := enumerateDXGIAdapters()
	if enumErr != nil {
		// Headless/service sessions can fail DXGI enumeration; retain the
		// compatibility fallback so an available vendor tool still works.
		if devices, err := Probe(ctx); err == nil {
			return devices, nil
		}
		if devices, err := probeIntelHost(ctx); err == nil {
			return devices, nil
		}
		return nil, enumErr
	}
	hasNVIDIA, hasIntel := dxgiPresentVendors(adapters)
	var lastErr error
	if hasNVIDIA {
		if devices, err := Probe(ctx); err == nil {
			return devices, nil
		} else {
			lastErr = err
		}
	}
	if hasIntel {
		if devices, err := probeIntelFromAdapters(ctx, adapters); err == nil {
			return devices, nil
		} else if lastErr == nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("gpu: no supported accelerator detected")
}

// dxgiPresentVendors reports which supported discrete/accelerator vendors are
// present in one DXGI enumeration, ignoring Microsoft Basic Render (0x1414)
// and software adapters.
func dxgiPresentVendors(adapters []dxgiAdapterDesc1) (nvidia, intel bool) {
	for _, a := range adapters {
		if a.Flags&2 != 0 || a.VendorID == 0x1414 {
			continue
		}
		switch a.VendorID {
		case 0x10DE:
			nvidia = true
		case 0x8086:
			intel = true
		}
	}
	return nvidia, intel
}
