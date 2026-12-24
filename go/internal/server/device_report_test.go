package server

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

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

// syncLogBuffer makes log capture safe when a previous test left a reporting
// goroutine finishing in the background.
type syncLogBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func captureReportLogs(t *testing.T) *syncLogBuffer {
	t.Helper()
	buf := &syncLogBuffer{}
	oldWriter, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	})
	return buf
}

// scriptedReportCatalog records every PUT and lets a test script its outcome.
type scriptedReportCatalog struct {
	reportCaptureCatalog
	attempts int
	put      func(attempt int, report flashhub.DeviceReport) error
}

func (c *scriptedReportCatalog) PutDevice(_ context.Context, deviceID string, report flashhub.DeviceReport) error {
	c.attempts++
	c.deviceIDs = append(c.deviceIDs, deviceID)
	c.reports = append(c.reports, report)
	if c.put != nil {
		return c.put(c.attempts, report)
	}
	return nil
}

func withoutReportRetryWait(t *testing.T, waits *[]time.Duration) {
	t.Helper()
	old := deviceReportWait
	deviceReportWait = func(ctx context.Context, delay time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if waits != nil {
			*waits = append(*waits, delay)
		}
		return nil
	}
	t.Cleanup(func() { deviceReportWait = old })
}

func TestReportDeviceLogsSkipWithoutCatalog(t *testing.T) {
	logs := captureReportLogs(t)
	s := &Server{}
	s.reportDevice(context.Background())
	if out := logs.String(); !strings.Contains(out, "device report skipped: FlashHub catalog is not configured") {
		t.Fatalf("missing skip log: %q", out)
	}
}

// An unavailable identity must be visible on every report attempt that skips,
// not only on the one-time identity resolution at startup.
func TestReportDeviceLogsSkipWithoutIdentity(t *testing.T) {
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	oldFacts := hostDeviceFacts
	hostDeviceFacts = func(context.Context) device.Facts { return device.Facts{} }
	t.Cleanup(func() { hostDeviceFacts = oldFacts })

	logs := captureReportLogs(t)
	catalog := &reportCaptureCatalog{}
	s := &Server{Catalog: catalog}
	s.reportDevice(context.Background())
	s.reportDevice(context.Background())

	if len(catalog.reports) != 0 {
		t.Fatalf("reports sent without identity: %d", len(catalog.reports))
	}
	want := "device report skipped: device identity unavailable: no stable device identity is available"
	if got := strings.Count(logs.String(), want); got != 2 {
		t.Fatalf("skip log count = %d, want 2; logs = %q", got, logs.String())
	}
}

func TestReportDeviceRetriesUntilSuccess(t *testing.T) {
	t.Setenv("FLASHCLI_LICENSE_CODE", "")
	t.Setenv("FLASHCLI_HARDWARE_VENDOR", "SensitiveVendor")
	t.Setenv("FLASHCLI_HARDWARE_MODEL", "SensitiveModel")
	t.Setenv("FLASHCLI_HARDWARE_SERIAL", "SensitiveSerial")
	logs := captureReportLogs(t)
	var waits []time.Duration
	withoutReportRetryWait(t, &waits)

	catalog := &scriptedReportCatalog{}
	catalog.put = func(attempt int, _ flashhub.DeviceReport) error {
		if attempt <= 2 {
			return errors.New("flashhub unavailable")
		}
		return nil
	}
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}
	s.reportDevice(context.Background())

	if catalog.attempts != 3 {
		t.Fatalf("attempts = %d, want 3", catalog.attempts)
	}
	wantWaits := []time.Duration{time.Second, 2 * time.Second}
	if len(waits) != len(wantWaits) {
		t.Fatalf("waits = %v, want %v", waits, wantWaits)
	}
	for i := range wantWaits {
		if waits[i] != wantWaits[i] {
			t.Fatalf("waits = %v, want %v", waits, wantWaits)
		}
	}
	out := logs.String()
	for _, want := range []string{
		"device report attempt 1/4 failed: flashhub unavailable; retrying in 1s",
		"device report attempt 2/4 failed: flashhub unavailable; retrying in 2s",
		"device report ok attempt=3/4",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("logs missing %q: %q", want, out)
		}
	}
	for _, secret := range []string{"SensitiveVendor", "SensitiveModel", "SensitiveSerial"} {
		if strings.Contains(out, secret) {
			t.Fatalf("report log leaked DMI hardware identity %q: %q", secret, out)
		}
	}
}

func TestReportDeviceStopsAfterThreeRetries(t *testing.T) {
	t.Setenv("FLASHCLI_LICENSE_CODE", "")
	logs := captureReportLogs(t)
	var waits []time.Duration
	withoutReportRetryWait(t, &waits)

	catalog := &scriptedReportCatalog{}
	catalog.put = func(int, flashhub.DeviceReport) error { return errors.New("still down") }
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}
	s.reportDevice(context.Background())

	if catalog.attempts != 4 {
		t.Fatalf("attempts = %d, want 1 initial + 3 retries", catalog.attempts)
	}
	wantWaits := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	if len(waits) != len(wantWaits) {
		t.Fatalf("waits = %v, want %v", waits, wantWaits)
	}
	for i := range wantWaits {
		if waits[i] != wantWaits[i] {
			t.Fatalf("waits = %v, want %v", waits, wantWaits)
		}
	}
	out := logs.String()
	if !strings.Contains(out, "device report failed after 4 attempts (3 retries): still down") {
		t.Fatalf("missing final failure log: %q", out)
	}
}

// A retry must not publish an old license code after the setting changed; the
// newer setting has already triggered its own report.
func TestReportDeviceAbandonsRetryWhenLicenseChanged(t *testing.T) {
	t.Setenv("FLASHCLI_LICENSE_CODE", "")
	logs := captureReportLogs(t)
	waits := []time.Duration{}
	withoutReportRetryWait(t, &waits)

	s := &Server{DeviceID: "flc_test"}
	s.setRuntimeLicenseCode("FH-OLD-0001")
	catalog := &scriptedReportCatalog{}
	catalog.put = func(_ int, report flashhub.DeviceReport) error {
		if report.LicenseCode != "FH-OLD-0001" {
			t.Errorf("attempt license_code = %q, want FH-OLD-0001", report.LicenseCode)
		}
		s.setRuntimeLicenseCode("FH-NEW-0001")
		return errors.New("flashhub unavailable")
	}
	s.Catalog = catalog
	s.reportDevice(context.Background())

	if catalog.attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (stale retry must be abandoned)", catalog.attempts)
	}
	if len(waits) != 0 {
		t.Fatalf("waited before abandoning stale retry: %v", waits)
	}
	if out := logs.String(); !strings.Contains(out, "device report abandoned after attempt 1/4: license setting changed") {
		t.Fatalf("missing superseded log: %q", out)
	}
}

func TestReportDeviceRetryStopsWhenContextCanceled(t *testing.T) {
	t.Setenv("FLASHCLI_LICENSE_CODE", "")
	logs := captureReportLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	old := deviceReportWait
	deviceReportWait = func(ctx context.Context, _ time.Duration) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}
	t.Cleanup(func() { deviceReportWait = old })

	catalog := &scriptedReportCatalog{}
	catalog.put = func(int, flashhub.DeviceReport) error { return errors.New("flashhub unavailable") }
	s := &Server{Catalog: catalog, DeviceID: "flc_test"}
	s.reportDevice(ctx)

	if catalog.attempts != 1 {
		t.Fatalf("attempts = %d, want 1 after cancellation during retry wait", catalog.attempts)
	}
	if out := logs.String(); !strings.Contains(out, "device report retry canceled: context canceled") {
		t.Fatalf("missing cancellation log: %q", out)
	}
}
