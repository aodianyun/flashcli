//go:build !windows

package gpu

import (
	"context"
	"strings"
)

// HostHasVendor reports whether the host's OS-native hardware enumeration
// exposes an adapter from vendor. On Linux this covers Windows+WSL Intel
// through the shared WSL adapter.
func HostHasVendor(ctx context.Context, vendor string) bool {
	devices, err := probeHostFallback(ctx)
	if err != nil {
		return false
	}
	for _, d := range devices {
		if strings.EqualFold(strings.TrimSpace(d.Vendor), strings.TrimSpace(vendor)) {
			return true
		}
	}
	return false
}

// HostShouldProvisionIntelWSL only applies to Windows hosts. The platform
// adapter keeps the same signature so setup code compiles everywhere.
func HostShouldProvisionIntelWSL(ctx context.Context) bool {
	return HostHasVendor(ctx, "intel")
}
