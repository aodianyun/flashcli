//go:build !windows

package gpu

import (
	"context"
	"errors"
)

// Native Linux Intel probing (DRM sysfs + Level Zero) is planned follow-up
// work; WSL shares the linux key and will use its own internal adapter later.
func probeIntelHost(context.Context) ([]Device, error) {
	return nil, errors.New("intel: probing is not implemented on this platform yet")
}
