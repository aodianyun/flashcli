package device

import (
	"context"
	"os"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/cpustat"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// HostFacts collects this host's hardware/runtime facts. They describe the
// current environment for reporting and initialize the persistent device id
// once when no identity store exists; an existing identity is never replaced
// automatically when these facts change (only an explicit refresh evaluates
// them against the stored id).
func HostFacts(ctx context.Context) Facts { return hostFacts(ctx, "", "") }

// HostFactsForTarget collects the same facts for a runtime on another target
// OS/arch (for example Windows initializing an identity for its WSL Linux
// service when no Windows-side identity exists yet).
func HostFactsForTarget(ctx context.Context, goos, goarch string) Facts {
	return hostFacts(ctx, strings.TrimSpace(goos), strings.TrimSpace(goarch))
}

func hostFacts(ctx context.Context, targetOS, targetArch string) Facts {
	facts := Facts{Host: ResolveHostUUID(ctx), CPUModel: cpustat.Model(ctx)}
	// Use one authoritative GPU monitor snapshot for both the runtime key and
	// the physical UUID set.
	devices, err := gpu.ProbeHost(ctx)
	if err == nil {
		if info := preflight.GPUInfoFromDevices(devices); info != nil {
			if targetOS == "" || targetArch == "" {
				facts.GPUModel = preflight.HostEnvKeyForInfo(info, "")
			} else {
				facts.GPUModel = preflight.HostEnvKeyForInfoTarget(info, targetOS, targetArch, "")
			}
			if info.Vendor == "amd" || info.Unified {
				facts.Integrated = true
			}
		}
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

// HostID returns FLASHCLI_DEVICE_ID or the persistent device id initialized
// from current host facts. An empty string means the store is unreadable or
// unavailable (the shared alias cache is then disabled).
func HostID(ctx context.Context) string {
	result, err := EnsureIdentity(ctx, EnsureOptions{
		EnvID: os.Getenv("FLASHCLI_DEVICE_ID"),
		Facts: HostFacts(ctx),
	})
	if err != nil {
		return ""
	}
	return result.DeviceID
}
