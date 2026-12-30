package server

import (
	"context"
	"log"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/device"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/version"
)

// deviceIdentity is resolved once per daemon from the persistent store (or an
// explicit override). The public API does not expose device_id except through
// the loopback-only diagnostics endpoint; it is otherwise used for FlashHub
// outbound calls.
type deviceIdentity struct {
	ID       string
	Source   string
	Origin   string
	Kind     string
	GPUModel string
	CPUModel string
}

// hostDeviceFacts is the shared identity-facts assembly. It is a variable only
// so tests can inject explicit host facts without touching real hardware.
var hostDeviceFacts = device.HostFacts

func (s *Server) ensureDeviceIdentity(ctx context.Context) deviceIdentity {
	s.deviceOnce.Do(func() {
		if s.DeviceID != "" {
			s.deviceID = s.DeviceID
			s.deviceIDSource = "configured"
			s.deviceIDOrigin = "configured"
			return
		}
		storePath := s.DeviceStorePath
		if storePath == "" {
			storePath = device.DefaultStorePath()
		}
		result, err := device.EnsureIdentity(ctx, device.EnsureOptions{
			Path:  storePath,
			EnvID: os.Getenv("FLASHCLI_DEVICE_ID"),
			Facts: hostDeviceFacts(ctx),
		})
		if err != nil {
			s.deviceIDErr = err
			log.Printf("device identity unavailable: %v", err)
			return
		}
		s.deviceID = result.DeviceID
		s.deviceIDSource = result.Source
		s.deviceIDOrigin = result.Origin
		s.deviceKind = result.Kind
		s.deviceGPUModel = result.GPUModel
		s.deviceCPUModel = result.CPUModel
		log.Printf("device identity ready source=%s origin=%s kind=%s gpu_model=%s", result.Source, result.Origin, result.Kind, result.GPUModel)
	})
	return deviceIdentity{
		ID:       s.deviceID,
		Source:   s.deviceIDSource,
		Origin:   s.deviceIDOrigin,
		Kind:     s.deviceKind,
		GPUModel: s.deviceGPUModel,
		CPUModel: s.deviceCPUModel,
	}
}

// deviceQueryID is the internal filter for FlashHub catalog requests.
func (s *Server) deviceQueryID(ctx context.Context) string {
	return s.ensureDeviceIdentity(ctx).ID
}

// reportModel is the current value sent as FlashHub's `gpu_model`. GPU hosts
// report their runtime key (for example sm89-cu130-linux-x86_64); CPU-only hosts
// report the CPU runtime key (cpu-linux-x86_64) instead of a CPU marketing name
// so FlashHub can classify the device consistently. The persistent device_id is
// independent of this value and does not change when the reported facts change.
func reportModel(identity deviceIdentity) string {
	return reportModelFor(identity, runtime.GOOS, runtime.GOARCH)
}

func reportModelFor(identity deviceIdentity, goos, goarch string) string {
	if model := strings.TrimSpace(identity.GPUModel); model != "" {
		// "unknown" is an internal identity placeholder, not a FlashHub GPU
		// key. Omit it so the report is not rejected as a malformed gpu_model;
		// binding can still happen through license_code or hardware.
		if model == "unknown" {
			return ""
		}
		return model
	}
	return preflight.HostEnvKeyForOS("", "", goos, goarch, "")
}

// licenseCode is the optional FlashHub license code sent with the device
// report. A runtime settings override (PATCH /api/v1/settings or desktop
// Settings) wins, including an explicit empty value that clears the report
// code. Otherwise an explicitly configured value (config file or
// --license-code) wins over FLASHCLI_LICENSE_CODE.
func (s *Server) licenseCode() string {
	s.licenseMu.RLock()
	overrideSet, override := s.licenseOverrideSet, s.licenseOverrideCode
	s.licenseMu.RUnlock()
	if overrideSet {
		return strings.TrimSpace(override)
	}
	if v := strings.TrimSpace(s.LicenseCode); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("FLASHCLI_LICENSE_CODE"))
}

func (s *Server) setRuntimeLicenseCode(code string) {
	s.licenseMu.Lock()
	s.licenseOverrideSet = true
	s.licenseOverrideCode = strings.TrimSpace(code)
	s.licenseMu.Unlock()
}

// deviceReport builds the payload published to FlashHub for this identity.
func (s *Server) deviceReport(ctx context.Context, identity deviceIdentity) flashhub.DeviceReport {
	hostname, _ := os.Hostname()
	hardware := device.HardwareInfo(ctx)
	return flashhub.DeviceReport{
		GPUModel:       reportModel(identity),
		DeviceName:     hostname,
		CLIVersion:     version.Version,
		LicenseCode:    s.licenseCode(),
		HardwareVendor: hardware.Vendor,
		HardwareModel:  hardware.Model,
		HardwareSerial: hardware.Serial,
	}
}

const (
	// deviceReportMaxRetries is the number of retries after the initial PUT.
	deviceReportMaxRetries = 3
	// deviceReportRetryBase is the wait before the first retry; each later
	// retry doubles it (1s, 2s, 4s). Every attempt keeps PutDevice's own
	// per-request timeout.
	deviceReportRetryBase = time.Second
)

// deviceReportBackoff returns the wait before retry number retry (1-based).
func deviceReportBackoff(retry int) time.Duration {
	return deviceReportRetryBase * time.Duration(1<<(retry-1))
}

// deviceReportWait sleeps between retries. It is a variable only so tests can
// avoid real delays.
var deviceReportWait = func(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// reportDevice publishes this host's binding facts to FlashHub. The id is
// idempotent. Every skip is logged with its reason; a failed PUT is retried up
// to deviceReportMaxRetries times with exponential backoff and the outcome is
// always logged. Reporting never blocks the gateway.
func (s *Server) reportDevice(ctx context.Context) {
	// Settings PATCH and startup both launch reports asynchronously. Serialize
	// the complete report cycle so an older in-flight request or retry cannot
	// arrive after a newer license report and restore stale binding state.
	s.deviceReportMu.Lock()
	defer s.deviceReportMu.Unlock()
	if s.Catalog == nil {
		log.Printf("device report skipped: FlashHub catalog is not configured")
		return
	}
	identity := s.ensureDeviceIdentity(ctx)
	if identity.ID == "" {
		log.Printf("device report skipped: device identity unavailable: %v", s.deviceIDErr)
		return
	}
	report := s.deviceReport(ctx, identity)
	// Initial attempt plus at most deviceReportMaxRetries retries.
	totalAttempts := deviceReportMaxRetries + 1
	for attempt := 1; attempt <= totalAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			log.Printf("device report canceled before attempt %d/%d: %v", attempt, totalAttempts, err)
			return
		}
		// The license code is the only mutable field in the report. A newer
		// setting has already triggered its own report, so retrying an older
		// payload could overwrite the newer binding; abandon it instead.
		if current := s.licenseCode(); current != report.LicenseCode {
			log.Printf("device report abandoned before attempt %d/%d: license setting changed", attempt, totalAttempts)
			return
		}
		err := s.Catalog.PutDevice(ctx, identity.ID, report)
		if err == nil {
			// DMI vendor/model/serial are upload-only fields; the logging
			// standard forbids writing hardware identity to logs.
			log.Printf("device report ok attempt=%d/%d gpu_model=%s", attempt, totalAttempts, report.GPUModel)
			return
		}
		if attempt == totalAttempts {
			log.Printf("device report failed after %d attempts (%d retries): %v", attempt, deviceReportMaxRetries, err)
			return
		}
		// Re-check before waiting too, so a superseded report does not hold a
		// retry slot for a delay it will never use.
		if current := s.licenseCode(); current != report.LicenseCode {
			log.Printf("device report abandoned after attempt %d/%d: license setting changed", attempt, totalAttempts)
			return
		}
		delay := deviceReportBackoff(attempt)
		log.Printf("device report attempt %d/%d failed: %v; retrying in %s", attempt, totalAttempts, err, delay)
		if err := deviceReportWait(ctx, delay); err != nil {
			log.Printf("device report retry canceled: %v", err)
			return
		}
	}
}
