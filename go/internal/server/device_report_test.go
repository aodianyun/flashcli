package server

import (
	"context"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/device"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

type reportCaptureCatalog struct {
	deviceIDs []string
	reports   []flashhub.DeviceReport
}

func (*reportCaptureCatalog) ListModels(context.Context, string, string, int, string, int, int) ([]flashhub.Repository, int, int, error) {
	return nil, 0, 0, nil
}

func (*reportCaptureCatalog) GetModel(context.Context, string, string, string, string, string) (flashhub.Repository, error) {
	return flashhub.Repository{}, nil
}

func (*reportCaptureCatalog) ListTags(context.Context) ([]flashhub.Tag, error) {
	return nil, nil
}

func (c *reportCaptureCatalog) PutDevice(_ context.Context, deviceID string, report flashhub.DeviceReport) error {
	c.deviceIDs = append(c.deviceIDs, deviceID)
	c.reports = append(c.reports, report)
	return nil
}

// A CPU-only host (including a Windows host whose GPU is not recognized yet)
// must still derive its device id from host facts and send the license code.
func TestReportDeviceWithCPUOnlyHostFacts(t *testing.T) {
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	t.Setenv("FLASHCLI_HARDWARE_VENDOR", "")
	t.Setenv("FLASHCLI_HARDWARE_MODEL", "")
	t.Setenv("FLASHCLI_HARDWARE_SERIAL", "")
	facts := device.Facts{
		Host:     device.HostUUID{Value: "00112233-4455-6677-8899-aabbccddeeff", Source: "smbios"},
		CPUModel: "Intel64 Family 6 Model 170 Stepping 4, GenuineIntel",
	}
	want, err := device.Derive(facts)
	if err != nil {
		t.Fatal(err)
	}
	old := hostDeviceFacts
	hostDeviceFacts = func(context.Context) device.Facts { return facts }
	t.Cleanup(func() { hostDeviceFacts = old })

	catalog := &reportCaptureCatalog{}
	s := &Server{Catalog: catalog}
	s.setRuntimeLicenseCode("FH-RUNTIME-INTEL-0001")
	s.reportDevice(context.Background())

	if len(catalog.reports) != 1 || len(catalog.deviceIDs) != 1 {
		t.Fatalf("device reports = %d ids = %v", len(catalog.reports), catalog.deviceIDs)
	}
	if catalog.deviceIDs[0] != want.DeviceID {
		t.Fatalf("reported device id = %q, want %q", catalog.deviceIDs[0], want.DeviceID)
	}
	report := catalog.reports[0]
	if report.LicenseCode != "FH-RUNTIME-INTEL-0001" || report.Payload()["license_code"] != "FH-RUNTIME-INTEL-0001" {
		t.Fatalf("reported license code = %q payload = %v", report.LicenseCode, report.Payload())
	}
	if !strings.HasPrefix(report.GPUModel, "cpu-") {
		t.Fatalf("CPU-only gpu_model = %q", report.GPUModel)
	}
}
