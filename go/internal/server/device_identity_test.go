package server

import (
	"context"
	"testing"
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
