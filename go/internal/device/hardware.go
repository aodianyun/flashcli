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
// report. Windows-managed WSL injects the Windows host's DMI values through the
// service environment because WSL sees only virtual-machine DMI; those values
// take precedence over the local platform probe.
func HardwareInfo(ctx context.Context) Hardware {
	if vendor, model, serial := os.Getenv("FLASHCLI_HARDWARE_VENDOR"), os.Getenv("FLASHCLI_HARDWARE_MODEL"), os.Getenv("FLASHCLI_HARDWARE_SERIAL"); strings.TrimSpace(vendor) != "" || strings.TrimSpace(model) != "" || strings.TrimSpace(serial) != "" {
		return Hardware{
			Vendor: strings.TrimSpace(vendor),
			Model:  strings.TrimSpace(model),
			Serial: strings.TrimSpace(serial),
		}
	}
	return hostHardware(ctx)
}

func readTrimmed(path string) string {
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(blob))
}
