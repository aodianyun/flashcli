//go:build windows

package setup

import (
	"context"
	"os"
	"os/exec"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/device"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// windowsDeviceID derives the opaque FlashHub device id from Windows host
// facts. Injecting it into the WSL service keeps the identity stable when the
// distro is deleted and re-created. An explicit FLASHCLI_DEVICE_ID wins.
func windowsDeviceID(ctx context.Context, linuxArch string) string {
	facts := device.Facts{
		Host:     device.ResolveHostUUID(ctx),
		CPUModel: windowsCPUModel(ctx),
	}
	if info := preflight.DetectGPU(); info != nil {
		// Describe the runtime cell WSL will run, not the Windows host key.
		facts.GPUModel = preflight.HostEnvKeyForOS(info.SM, info.CudaTag, "linux", linuxArch, "")
	}
	if devices, err := gpu.Probe(ctx); err == nil {
		for _, d := range devices {
			if strings.TrimSpace(d.UUID) != "" {
				facts.GPUUUIDs = append(facts.GPUUUIDs, d.UUID)
			}
		}
	}
	if len(facts.GPUUUIDs) > 0 && strings.TrimSpace(facts.GPUModel) == "" {
		facts.GPUModel = "unknown"
	}
	result, err := device.Resolve(os.Getenv("FLASHCLI_DEVICE_ID"), facts)
	if err != nil {
		return ""
	}
	return result.DeviceID
}

// windowsCPUModel is only used on CPU-only hosts; it is a stable Windows fact.
func windowsCPUModel(_ context.Context) string {
	if value := strings.TrimSpace(os.Getenv("PROCESSOR_IDENTIFIER")); value != "" {
		return value
	}
	out, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"(Get-CimInstance Win32_Processor).Name").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
