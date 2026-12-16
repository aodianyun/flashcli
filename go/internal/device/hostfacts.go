package device

import (
	"context"
	"os"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// HostFacts collects the stable facts used to derive this host's device id.
// Both the daemon and the CLI use the same derivation; the CLI needs it to
// scope the shared model alias cache.
func HostFacts(ctx context.Context) Facts {
	facts := Facts{Host: ResolveHostUUID(ctx), CPUModel: hostCPUModel()}
	if info := preflight.DetectGPU(); info != nil {
		facts.GPUModel = preflight.HostEnvKeyForInfo(info, "")
		if info.Vendor == "amd" || info.Unified {
			facts.Integrated = true
		}
	}
	devices, err := gpu.Probe(ctx)
	if err != nil {
		devices, err = gpu.ProbeAMD(ctx)
	}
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
