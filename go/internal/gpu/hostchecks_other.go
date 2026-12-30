//go:build !linux

package gpu

import "context"

// IntelHostChecks has no WSL-specific checks outside Linux guests.
func IntelHostChecks(context.Context, []Device) []HostCheck {
	return nil
}
