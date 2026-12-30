//go:build windows

package setup

import "context"

// windowsDeviceID returns the persistent Windows-side device identity for WSL
// injection. An explicit FLASHCLI_DEVICE_ID wins; otherwise an existing store
// is reused and only first-time initialization derives it once.
func windowsDeviceID(ctx context.Context, linuxArch string) string {
	result, err := ensureWindowsDeviceIdentity(ctx, linuxArch, "", "")
	if err != nil {
		return ""
	}
	return result.DeviceID
}
