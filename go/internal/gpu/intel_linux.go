//go:build linux

package gpu

import (
	"context"
	"errors"
	"os"
)

// probeIntelHost routes Linux hosts to the Windows+WSL DXCore adapter when the
// WSL GPU bridge is present. Native Linux Intel probing (DRM sysfs + Level
// Zero) remains separate follow-up work; WSL keeps the linux OS key.
func probeIntelHost(ctx context.Context) ([]Device, error) {
	if _, err := os.Stat(wslDXGDevicePath); err == nil {
		return probeWSLIntel(ctx)
	}
	return nil, errors.New("intel: probing is not implemented on this platform yet")
}
