//go:build windows

package setup

import (
	"context"
	"os"

	"github.com/aodianyun/flashcli/go/internal/device"
)

// windowsDeviceID derives the opaque FlashHub device id from Windows host
// facts. Injecting it into the WSL service keeps the identity stable when the
// distro is deleted and re-created. An explicit FLASHCLI_DEVICE_ID wins.
func windowsDeviceID(ctx context.Context, linuxArch string) string {
	// Describe the runtime cell WSL will run, not the Windows host key.
	result, err := device.Resolve(os.Getenv("FLASHCLI_DEVICE_ID"), device.HostFactsForTarget(ctx, "linux", linuxArch))
	if err != nil {
		return ""
	}
	return result.DeviceID
}
