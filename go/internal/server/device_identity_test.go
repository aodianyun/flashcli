package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/device"
)

func TestReportModelUsesCpuRuntimeKey(t *testing.T) {
	for _, tc := range []struct {
		goos, goarch, want string
	}{
		{"linux", "amd64", "cpu-linux-x86_64"},
		{"windows", "amd64", "cpu-windows-x86_64"},
	} {
		got := reportModelFor(deviceIdentity{CPUModel: "AMD Ryzen 7 5700X 8-Core Processor"}, tc.goos, tc.goarch)
		if got != tc.want {
			t.Fatalf("cpu report model for %s/%s = %q, want %s", tc.goos, tc.goarch, got, tc.want)
		}
	}
	if got := reportModel(deviceIdentity{GPUModel: "sm89-cu130-linux-x86_64"}); got != "sm89-cu130-linux-x86_64" {
		t.Fatalf("gpu report model = %q", got)
	}
	if got := reportModel(deviceIdentity{GPUModel: "gfx1151-rocm102-linux-x86_64"}); got != "gfx1151-rocm102-linux-x86_64" {
		t.Fatalf("amd report model = %q", got)
	}
	if got := reportModel(deviceIdentity{GPUModel: "unknown"}); got != "" {
		t.Fatalf("unknown placeholder must be omitted from the report, got %q", got)
	}
}

func TestDeviceIdentityPersistsAcrossEnvironmentChanges(t *testing.T) {
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	storePath := filepath.Join(t.TempDir(), "device-id")
	factsA := device.Facts{
		Host:       device.HostUUID{Value: "00112233-4455-6677-8899-aabbccddeeff", Source: "smbios"},
		CPUModel:   "Test CPU A",
		GPUModel:   "xelp-ze-windows-x86_64",
		Integrated: true,
	}
	want, err := device.Derive(factsA)
	if err != nil {
		t.Fatal(err)
	}
	current := factsA
	oldFacts := hostDeviceFacts
	hostDeviceFacts = func(context.Context) device.Facts { return current }
	t.Cleanup(func() { hostDeviceFacts = oldFacts })

	first := &Server{DeviceStorePath: storePath}
	id1 := first.ensureDeviceIdentity(context.Background())
	if id1.ID != want.DeviceID || id1.Source != device.SourcePersisted || id1.Origin != device.OriginLegacyV1 {
		t.Fatalf("first identity = %+v, want id=%s persisted legacy-v1", id1, want.DeviceID)
	}

	// A later daemon start sees entirely different environment facts (for
	// example a driver/runtime or GPU probe change) but must keep the same id
	// while reporting the current gpu_model.
	current = device.Facts{
		Host:     device.HostUUID{Value: "different-host", Source: "smbios"},
		CPUModel: "Test CPU B",
		GPUModel: "sm120-cu130-windows-x86_64",
		GPUUUIDs: []string{"gpu-new"},
	}
	second := &Server{DeviceStorePath: storePath}
	id2 := second.ensureDeviceIdentity(context.Background())
	if id2.ID != id1.ID {
		t.Fatalf("persisted identity changed after environment change: %s -> %s", id1.ID, id2.ID)
	}
	if id2.Source != device.SourcePersisted || id2.Origin != device.OriginLegacyV1 {
		t.Fatalf("second identity source = %+v", id2)
	}
	if id2.GPUModel != "sm120-cu130-windows-x86_64" {
		t.Fatalf("reported gpu_model = %q, want current environment", id2.GPUModel)
	}

	// Loopback diagnostics expose the persisted source and origin.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/device-info", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	second.deviceInfo(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("device-info status = %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["device_id"] != id1.ID || body["device_id_source"] != device.SourcePersisted || body["device_id_origin"] != device.OriginLegacyV1 {
		t.Fatalf("device-info identity = %v", body)
	}

	// Only an explicit refresh recomputes the identity from current facts, and
	// only when those facts derive a different id.
	if _, changed, err := device.RefreshIdentity(context.Background(), storePath, current); err != nil || !changed {
		t.Fatalf("changed refresh = changed=%v err=%v", changed, err)
	}
	third := &Server{DeviceStorePath: storePath}
	id3 := third.ensureDeviceIdentity(context.Background())
	if id3.ID == id1.ID || id3.Origin != device.OriginManualRefresh {
		t.Fatalf("identity after refresh = %+v, old=%s", id3, id1.ID)
	}
}

func TestDeviceReportLicenseCodeConfigWinsOverEnv(t *testing.T) {
	t.Setenv("FLASHCLI_HARDWARE_VENDOR", "ASUSTeK COMPUTER INC.")
	t.Setenv("FLASHCLI_HARDWARE_MODEL", "ESC4000A-E10")
	t.Setenv("FLASHCLI_HARDWARE_SERIAL", "SRV-ASUS-9001")
	t.Setenv("FLASHCLI_LICENSE_CODE", "  FH-ENV-0001  ")
	identity := deviceIdentity{GPUModel: "sm89-cu130-linux-x86_64"}

	s := &Server{}
	report := s.deviceReport(context.Background(), identity)
	if report.LicenseCode != "FH-ENV-0001" {
		t.Fatalf("env license_code = %q", report.LicenseCode)
	}
	if report.Payload()["license_code"] != "FH-ENV-0001" {
		t.Fatalf("payload license_code = %v", report.Payload()["license_code"])
	}

	s.LicenseCode = "  FH-CONFIG-0001  "
	report = s.deviceReport(context.Background(), identity)
	if report.LicenseCode != "FH-CONFIG-0001" || report.Payload()["license_code"] != "FH-CONFIG-0001" {
		t.Fatalf("configured license_code was not used: %+v", report.Payload())
	}

	s.setRuntimeLicenseCode("  FH-RUNTIME-0001  ")
	report = s.deviceReport(context.Background(), identity)
	if report.LicenseCode != "FH-RUNTIME-0001" || report.Payload()["license_code"] != "FH-RUNTIME-0001" {
		t.Fatalf("runtime license_code did not win: %+v", report.Payload())
	}

	// An explicitly cleared runtime value shadows the config and environment.
	s.setRuntimeLicenseCode("  ")
	report = s.deviceReport(context.Background(), identity)
	if _, ok := report.Payload()["license_code"]; ok || report.LicenseCode != "" {
		t.Fatalf("cleared runtime license_code fell back: %+v", report.Payload())
	}
}

func TestDeviceReportOmitsUnsetLicenseCode(t *testing.T) {
	t.Setenv("FLASHCLI_LICENSE_CODE", "  ")
	t.Setenv("FLASHCLI_HARDWARE_VENDOR", "ASUSTeK COMPUTER INC.")
	t.Setenv("FLASHCLI_HARDWARE_MODEL", "ESC4000A-E10")
	s := &Server{}
	report := s.deviceReport(context.Background(), deviceIdentity{GPUModel: "unknown"})
	if report.GPUModel != "" {
		t.Fatalf("gpu_model = %q, want omitted unknown", report.GPUModel)
	}
	body := report.Payload()
	if _, ok := body["license_code"]; ok {
		t.Fatalf("blank license_code was uploaded: %v", body)
	}
	if _, ok := body["gpu_model"]; ok {
		t.Fatalf("unknown placeholder was uploaded: %v", body)
	}
}
