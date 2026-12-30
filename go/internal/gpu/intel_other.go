//go:build !windows && !linux

package gpu

import (
	"context"
	"errors"
)

// Native Linux Intel probing (DRM sysfs + Level Zero) is planned follow-up
// work; Windows+WSL is implemented by the linux-specific DXCore adapter.
func probeIntelHost(context.Context) ([]Device, error) {
	return nil, errors.New("intel: probing is not implemented on this platform yet")
}
