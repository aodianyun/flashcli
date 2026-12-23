package device

import (
	"context"
	"os"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/cpustat"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// HostFacts collects the stable facts used to derive this host's device id.
// CLI, flashserver, and the Windows WSL installer all call this assembly;
// platform mechanics come from the device and cpustat adapters.
func HostFacts(ctx context.Context) Facts { return hostFacts(ctx, "", "") }

// HostFactsForTarget collects the same facts for a runtime on another target
// OS/arch (for example Windows supplying an id to its WSL Linux service).
func HostFactsForTarget(ctx context.Context, goos, goarch string) Facts {
	return hostFacts(ctx, strings.TrimSpace(goos), strings.TrimSpace(goarch))
}

func hostFacts(ctx context.Context, targetOS, targetArch string) Facts {
	facts := Facts{Host: ResolveHostUUID(ctx), CPUModel: cpustat.Model(ctx)}
	if info := preflight.DetectGPU(); info != nil {
		switch {
		case targetOS == "" || targetArch == "":
			facts.GPUModel = preflight.HostEnvKeyForInfo(info, "")
		case strings.EqualFold(info.Vendor, "amd"):
			facts.GPUModel = preflight.HostEnvKeyForAccel("amd", info.Accel, info.RuntimeTag, targetOS, targetArch, "")
		default:
			facts.GPUModel = preflight.HostEnvKeyForOS(info.SM, info.CudaTag, targetOS, targetArch, "")
		}
		if info.Vendor == "amd" || info.Unified {
			facts.Integrated = true
		}
	}
	// Use the authoritative GPU monitor path (NVML/process/AMD fallbacks live
	// there) so identity facts share the same probe and static cache as the
	// scheduler and preflight.
	devices, err := gpu.ProbeHost(ctx)
	if err == nil {
		for _, d := range devices {
			if strings.TrimSpace(d.UUID) != "" {
				facts.GPUUUIDs = append(facts.GPUUUIDs, d.UUID)
			}
			if d.UnifiedMemory {
				facts.Integrated = true
			}
		}
	}
	if len(facts.GPUUUIDs) > 0 && strings.TrimSpace(facts.GPUModel) == "" {
		facts.GPUModel = "unknown"
	}
	return facts
}

// HostID returns FLASHCLI_DEVICE_ID or the derived device id. An empty string
// means identity is unavailable (the shared alias cache is then disabled).
func HostID(ctx context.Context) string {
	result, err := Resolve(os.Getenv("FLASHCLI_DEVICE_ID"), HostFacts(ctx))
	if err != nil {
		return ""
	}
	return result.DeviceID
}
