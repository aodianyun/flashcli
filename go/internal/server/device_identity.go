package server

import (
	"context"
	"log"
	"os"
	"runtime"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/device"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/version"
)

// deviceIdentity is resolved once per daemon and never persisted. The public
// API does not expose device_id; it is only used for FlashHub outbound calls.
type deviceIdentity struct {
	ID       string
	Source   string
	Kind     string
	GPUModel string
	CPUModel string
}

func (s *Server) ensureDeviceIdentity(ctx context.Context) deviceIdentity {
	s.deviceOnce.Do(func() {
		if s.DeviceID != "" {
			s.deviceID = s.DeviceID
			s.deviceIDSource = "configured"
			return
		}
		inv := s.inventory(ctx)
		gpuModel := ""
		integrated := false
		if inv.Vendor == "amd" && inv.Accel != "" {
			gpuModel = preflight.HostEnvKeyForAccel("amd", inv.Accel, inv.RuntimeTag, runtime.GOOS, runtime.GOARCH, "")
			integrated = true
		} else if info := s.gpuStaticInfo(); info != nil {
			gpuModel = preflight.HostEnvKeyForInfo(info, "")
			integrated = info.Vendor == "amd" || info.Unified
		}
		if gpuModel == "" {
			for _, d := range inv.Devices {
				if d.Kind != "cuda" || d.ID != "0" {
					continue
				}
				sm := strings.ReplaceAll(d.ComputeCap, ".", "")
				if sm != "" {
					gpuModel = preflight.HostEnvKeyFor(sm, inv.CUDATag, "")
				}
				break
			}
		}
		if len(inv.GPUUUIDs) > 0 && gpuModel == "" {
			gpuModel = "unknown"
		}
		for _, d := range inv.Devices {
			if d.UnifiedMemory {
				integrated = true
			}
		}
		facts := device.Facts{
			Host:       device.ResolveHostUUID(ctx),
			GPUModel:   gpuModel,
			GPUUUIDs:   inv.GPUUUIDs,
			CPUModel:   inv.CPUModel,
			Integrated: integrated && len(inv.GPUUUIDs) == 0,
		}
		result, err := device.Resolve(os.Getenv("FLASHCLI_DEVICE_ID"), facts)
		if err != nil {
			log.Printf("device identity unavailable: %v", err)
			return
		}
		s.deviceID = result.DeviceID
		s.deviceIDSource = result.Source
		s.deviceKind = result.Kind
		s.deviceGPUModel = result.GPUModel
		s.deviceCPUModel = result.CPUModel
		log.Printf("device identity ready source=%s kind=%s gpu_model=%s", result.Source, result.Kind, result.GPUModel)
	})
	return deviceIdentity{
		ID:       s.deviceID,
		Source:   s.deviceIDSource,
		Kind:     s.deviceKind,
		GPUModel: s.deviceGPUModel,
		CPUModel: s.deviceCPUModel,
	}
}

// deviceQueryID is the internal filter for FlashHub catalog requests.
func (s *Server) deviceQueryID(ctx context.Context) string {
	return s.ensureDeviceIdentity(ctx).ID
}

// reportModel is the value sent as FlashHub's `gpu_model`. GPU hosts report
// their runtime key (for example sm89-cu130-linux-x86_64); CPU-only hosts report
// the CPU runtime key (cpu-linux-x86_64) instead of a CPU marketing name so
// FlashHub can classify the device consistently. The device_id derivation still
// uses the normalized CPU model, so this does not change an existing identity.
func reportModel(identity deviceIdentity) string {
	return reportModelFor(identity, runtime.GOOS, runtime.GOARCH)
}

func reportModelFor(identity deviceIdentity, goos, goarch string) string {
	if identity.GPUModel != "" {
		return identity.GPUModel
	}
	return preflight.HostEnvKeyForOS("", "", goos, goarch, "")
}

// deviceReport builds the payload published to FlashHub for this identity.
func (s *Server) deviceReport(ctx context.Context, identity deviceIdentity) flashhub.DeviceReport {
	hostname, _ := os.Hostname()
	hardware := device.HardwareInfo(ctx)
	return flashhub.DeviceReport{
		GPUModel:       reportModel(identity),
		DeviceName:     hostname,
		CLIVersion:     version.Version,
		HardwareVendor: hardware.Vendor,
		HardwareModel:  hardware.Model,
		HardwareSerial: hardware.Serial,
	}
}

// reportDevice publishes this host's binding facts to FlashHub. The id is
// idempotent; failures are logged and never block the gateway.
func (s *Server) reportDevice(ctx context.Context) {
	if s.Catalog == nil {
		return
	}
	identity := s.ensureDeviceIdentity(ctx)
	if identity.ID == "" {
		return
	}
	report := s.deviceReport(ctx, identity)
	if err := s.Catalog.PutDevice(ctx, identity.ID, report); err != nil {
		log.Printf("device report failed: %v", err)
		return
	}
	log.Printf("device report ok gpu_model=%s hardware=%s/%s", report.GPUModel, report.HardwareVendor, report.HardwareModel)
}
