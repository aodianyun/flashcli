package device

import (
	"context"
	"os"
	"strings"
)

// Hardware is the raw physical-machine identity reported to FlashHub. The
// server normalizes vendor/model/serial; the host copies DMI values unchanged.
type Hardware struct {
	Vendor string
	Model  string
	Serial string
}

// HardwareInfo returns the host's raw hardware identity for the FlashHub device
// report. Unreadable values (permissions, non-DMI platforms) are empty.
func HardwareInfo(ctx context.Context) Hardware {
	return hostHardware(ctx)
}

func readTrimmed(path string) string {
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(blob))
}
