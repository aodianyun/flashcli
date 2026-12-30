//go:build windows

package gpu

import (
	"context"
	"strings"
)

// HostHasVendor reports whether the host's OS-native hardware enumeration
// exposes a non-software adapter from vendor (intel, nvidia, amd). The
// installer uses it before provisioning WSL runtime packages for hardware that
// is actually present; it does not initialize vendor runtimes.
func HostHasVendor(ctx context.Context, vendor string) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	vendorID, ok := vendorIDForName(vendor)
	if !ok {
		return false
	}
	adapters, err := enumerateDXGIAdapters()
	if err != nil {
		return false
	}
	return dxgiHasVendor(adapters, vendorID)
}

func vendorIDForName(vendor string) (uint32, bool) {
	switch strings.ToLower(strings.TrimSpace(vendor)) {
	case "intel":
		return 0x8086, true
	case "nvidia":
		return 0x10DE, true
	case "amd":
		return 0x1002, true
	default:
		return 0, false
	}
}

// HostShouldProvisionIntelWSL reports whether Windows should prepare the WSL
// Intel compute/SYCL runtime. The WSL probe prefers NVIDIA then AMD before
// Intel, so a hybrid host with a working discrete GPU never selects the Intel
// adapter and must not fail install on Intel repository/package access.
func HostShouldProvisionIntelWSL(ctx context.Context) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	adapters, err := enumerateDXGIAdapters()
	if err != nil {
		return false
	}
	return shouldProvisionIntelWSL(adapters)
}

func shouldProvisionIntelWSL(adapters []dxgiAdapterDesc1) bool {
	if !dxgiHasVendor(adapters, 0x8086) {
		return false
	}
	return !dxgiHasVendor(adapters, 0x10DE) && !dxgiHasVendor(adapters, 0x1002)
}

func dxgiHasVendor(adapters []dxgiAdapterDesc1, vendorID uint32) bool {
	for _, a := range adapters {
		if a.Flags&2 != 0 || a.VendorID == 0x1414 {
			continue
		}
		if a.VendorID == vendorID {
			return true
		}
	}
	return false
}
