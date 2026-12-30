package setup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/device"
)

func refreshFactsA() device.Facts {
	return device.Facts{
		Host:       device.HostUUID{Value: "host-a", Source: "smbios"},
		CPUModel:   "cpu-a",
		GPUModel:   "xelp-ze-windows-x86_64",
		Integrated: true,
	}
}

func refreshFactsB() device.Facts {
	return device.Facts{
		Host:       device.HostUUID{Value: "host-a", Source: "smbios"},
		CPUModel:   "cpu-a",
		GPUModel:   "sm120-cu130-windows-x86_64",
		GPUUUIDs:   []string{"gpu-b"},
		Integrated: false,
	}
}

func pinRefreshFacts(t *testing.T, host, target device.Facts) {
	t.Helper()
	oldHost := deviceHostFacts
	oldTarget := deviceTargetFacts
	deviceHostFacts = func(context.Context) device.Facts { return host }
	deviceTargetFacts = func(context.Context, string, string) device.Facts { return target }
	t.Cleanup(func() {
		deviceHostFacts = oldHost
		deviceTargetFacts = oldTarget
	})
}

func TestRefreshDeviceIDRequiresConfirmation(t *testing.T) {
	err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, Options{
		Action:          "refresh-device-id",
		RefreshDeviceID: true,
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "refresh-device-id") || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("confirmation error = %v", err)
	}
}

func TestRefreshDeviceIDPreviewFlagRequiresRefreshAction(t *testing.T) {
	err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, Options{
		Action:          "install",
		PreviewDeviceID: true,
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--preview requires refresh-device-id") {
		t.Fatalf("preview flag error = %v", err)
	}
}

func TestRefreshDeviceIDUnsupportedOS(t *testing.T) {
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	err := refreshDeviceID(context.Background(), Env{OS: "darwin", Arch: "arm64"}, Options{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not supported on darwin") {
		t.Fatalf("unsupported OS error = %v", err)
	}
}

func TestRefreshDeviceIDDerivationFailureKeepsState(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, device.Facts{}, device.Facts{})
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "flashserver", "model-aliases.json")
	if err := os.MkdirAll(filepath.Dir(alias), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, []byte(`{"version":1,"models":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := 0
	oldRestart := restartNativeRuntime
	restartNativeRuntime = func(context.Context, Options) error {
		restarted++
		return nil
	}
	t.Cleanup(func() { restartNativeRuntime = oldRestart })
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, PreviewDeviceID: true,
	}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "preview device identity refresh") {
		t.Fatalf("preview derivation error = %v", err)
	}
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, ServiceName: "flashserver",
	}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "refresh device identity") {
		t.Fatalf("apply derivation error = %v", err)
	}
	if restarted != 0 {
		t.Fatalf("failed refresh restarted %d times", restarted)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != oldRec.DeviceID || rec.Source != device.OriginLegacyV1 {
		t.Fatalf("failed refresh changed store = %+v, old=%+v, err=%v", rec, oldRec, err)
	}
	if _, err := os.Stat(alias); err != nil {
		t.Fatalf("failed refresh removed alias cache: %v", err)
	}
}

func TestRefreshDeviceIDRejectsEnvOverride(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsB(), refreshFactsA())
	storePath := windowsDeviceStorePath()
	old, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_DEVICE_ID", "flc_custom_override")
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{Backend: "native", Home: t.TempDir()}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "FLASHCLI_DEVICE_ID") {
		t.Fatalf("env override refresh error = %v", err)
	}
	stored, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || stored.DeviceID != old.DeviceID {
		t.Fatalf("env override refresh changed store: %+v, ok=%v err=%v (old %s)", stored, ok, err, old.DeviceID)
	}
}

func TestRefreshNativeWindowsDeviceIDSkipsWhenUnchanged(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsA(), refreshFactsA())
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "flashserver", "model-aliases.json")
	if err := os.MkdirAll(filepath.Dir(alias), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, []byte(`{"version":1,"models":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := 0
	oldRestart := restartNativeRuntime
	restartNativeRuntime = func(context.Context, Options) error {
		restarted++
		return nil
	}
	t.Cleanup(func() { restartNativeRuntime = oldRestart })

	var previewOut bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, PreviewDeviceID: true,
	}, &previewOut); err != nil {
		t.Fatalf("preview: %v\n%s", err, previewOut.String())
	}
	if !strings.Contains(previewOut.String(), "DEVICE_ID_REFRESH changed=false") {
		t.Fatalf("preview output = %q", previewOut.String())
	}
	if restarted != 0 {
		t.Fatalf("preview restarted %d times", restarted)
	}

	var out bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, ServiceName: "flashserver",
	}, &out); err != nil {
		t.Fatalf("refresh unchanged: %v\n%s", err, out.String())
	}
	if restarted != 0 {
		t.Fatalf("unchanged refresh restarted %d times", restarted)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != oldRec.DeviceID || rec.Source != device.OriginLegacyV1 {
		t.Fatalf("unchanged refresh record = %+v, old=%+v err=%v", rec, oldRec, err)
	}
	if _, err := os.Stat(alias); err != nil {
		t.Fatalf("unchanged refresh touched alias cache: %v", err)
	}
	if !strings.Contains(out.String(), "DEVICE_ID_REFRESH changed=false") || !strings.Contains(out.String(), "unchanged") {
		t.Fatalf("unchanged output = %q", out.String())
	}
}

func TestRefreshNativeWindowsDeviceIDUpdatesWhenChanged(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsB(), refreshFactsB())
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "flashserver", "model-aliases.json")
	if err := os.MkdirAll(filepath.Dir(alias), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, []byte(`{"version":1,"models":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := 0
	oldRestart := restartNativeRuntime
	restartNativeRuntime = func(ctx context.Context, opts Options) error {
		restarted++
		return nil
	}
	t.Cleanup(func() { restartNativeRuntime = oldRestart })

	var previewOut bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, PreviewDeviceID: true,
	}, &previewOut); err != nil {
		t.Fatalf("preview: %v\n%s", err, previewOut.String())
	}
	if !strings.Contains(previewOut.String(), "DEVICE_ID_REFRESH changed=true") {
		t.Fatalf("preview output = %q", previewOut.String())
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != oldRec.DeviceID {
		t.Fatalf("preview changed store: %+v ok=%v err=%v", rec, ok, err)
	}
	if restarted != 0 {
		t.Fatalf("preview restarted %d times", restarted)
	}

	want, err := device.Derive(refreshFactsB())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, ServiceName: "flashserver",
	}, &out); err != nil {
		t.Fatalf("refresh changed: %v\n%s", err, out.String())
	}
	if restarted != 1 {
		t.Fatalf("restart calls = %d, want 1", restarted)
	}
	rec, ok, err = device.ReadStore(storePath)
	if err != nil || !ok {
		t.Fatalf("read refreshed store: %+v %v %v", rec, ok, err)
	}
	if rec.DeviceID != want.DeviceID || rec.Source != device.OriginManualRefresh {
		t.Fatalf("refreshed record = %+v, want id=%s manual-refresh", rec, want.DeviceID)
	}
	if _, err := os.Stat(alias); !os.IsNotExist(err) {
		t.Fatalf("alias cache not removed: %v", err)
	}
	if !strings.Contains(out.String(), "DEVICE_ID_REFRESH changed=true") || !strings.Contains(out.String(), "Device identity refreshed") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestRefreshNativeWindowsDeviceIDRollsBackWhenRestartFails(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsB(), refreshFactsB())
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	restartErr := errors.New("agent restart failed")
	restarted := 0
	oldRestart := restartNativeRuntime
	restartNativeRuntime = func(context.Context, Options) error {
		restarted++
		return restartErr
	}
	t.Cleanup(func() { restartNativeRuntime = oldRestart })
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, ServiceName: "flashserver",
	}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "restart flashserver") {
		t.Fatalf("restart failure error = %v", err)
	}
	if restarted != 1 {
		t.Fatalf("restart calls = %d, want 1", restarted)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != oldRec.DeviceID || rec.Source != device.OriginLegacyV1 {
		t.Fatalf("failed restart did not roll back store: %+v old=%+v err=%v", rec, oldRec, err)
	}
	restartErr = nil
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, ServiceName: "flashserver",
	}, &bytes.Buffer{}); err != nil {
		t.Fatalf("retry after rollback: %v", err)
	}
	rec, ok, err = device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID == oldRec.DeviceID {
		t.Fatalf("retry did not apply refresh: %+v old=%+v err=%v", rec, oldRec, err)
	}
}

func TestRefreshWSLDeviceIDReadFailureLeavesStoreForRetry(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsA(), refreshFactsB())
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	oldRead := wslRefreshReadUnitFile
	oldWrite := wslRefreshWriteUnitFile
	oldSystemctl := wslRefreshSystemctl
	oldRemove := wslRefreshRemoveFile
	wslRefreshReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		return nil, errors.New("wsl unavailable")
	}
	wslRefreshWriteUnitFile = func(context.Context, Options, string, []byte) error { return nil }
	wslRefreshSystemctl = func(context.Context, Options, string, ...string) error { return nil }
	wslRefreshRemoveFile = func(context.Context, Options, string) error { return nil }
	t.Cleanup(func() {
		wslRefreshReadUnitFile = oldRead
		wslRefreshWriteUnitFile = oldWrite
		wslRefreshSystemctl = oldSystemctl
		wslRefreshRemoveFile = oldRemove
	})
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "wsl", DistroExplicit: true, Distro: "flashserver_ubuntu",
		ServiceName: "flashserver", Home: "/var/lib/flashserver/.flashcli",
		ConfigPath: "/etc/flashserver/config.json",
	}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "read WSL service unit") {
		t.Fatalf("read failure error = %v", err)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != oldRec.DeviceID || rec.Source != device.OriginLegacyV1 {
		t.Fatalf("failed WSL refresh mutated store: %+v old=%+v err=%v", rec, oldRec, err)
	}
	preview, err := device.PreviewRefreshIdentity(storePath, refreshFactsB())
	if err != nil || !preview.Changed {
		t.Fatalf("retry preview = %+v err=%v, want still changed", preview, err)
	}
}

func TestRefreshNativeWindowsDeviceIDAgentManagedDefersRestart(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsB(), refreshFactsB())
	storePath := windowsDeviceStorePath()
	if _, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	}); err != nil {
		t.Fatal(err)
	}
	restarted := 0
	oldRestart := restartNativeRuntime
	restartNativeRuntime = func(context.Context, Options) error {
		restarted++
		return nil
	}
	t.Cleanup(func() { restartNativeRuntime = oldRestart })
	var out bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: t.TempDir(), AgentManaged: true,
	}, &out); err != nil {
		t.Fatal(err)
	}
	if restarted != 0 {
		t.Fatalf("agent-managed refresh restarted via Agent %d times", restarted)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.Source != device.OriginManualRefresh {
		t.Fatalf("refresh record = %+v, ok=%v err=%v", rec, ok, err)
	}
}

func TestRefreshDeviceIDAutoSelectsInstalledWSLFlavor(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	stateDir := filepath.Join(local, "flashcli-desktop")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "installed-flavor.txt"), []byte("wsl\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldRead := wslRefreshReadUnitFile
	oldWrite := wslRefreshWriteUnitFile
	oldSystemctl := wslRefreshSystemctl
	oldRemove := wslRefreshRemoveFile
	oldRestart := restartNativeRuntime
	var targetOS, targetArch string
	oldHost := deviceHostFacts
	oldTarget := deviceTargetFacts
	deviceHostFacts = func(context.Context) device.Facts { return refreshFactsA() }
	deviceTargetFacts = func(_ context.Context, goos, goarch string) device.Facts {
		targetOS, targetArch = goos, goarch
		return refreshFactsB()
	}
	wslRefreshReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		return []byte("[Service]\nEnvironment=FLASHCLI_DEVICE_ID=flc_0123456789abcdef0123456789abcdef\n"), nil
	}
	wslRefreshWriteUnitFile = func(context.Context, Options, string, []byte) error { return nil }
	wslRefreshSystemctl = func(context.Context, Options, string, ...string) error { return nil }
	wslRefreshRemoveFile = func(context.Context, Options, string) error { return nil }
	nativeRestarts := 0
	restartNativeRuntime = func(context.Context, Options) error {
		nativeRestarts++
		return nil
	}
	t.Cleanup(func() {
		deviceHostFacts = oldHost
		deviceTargetFacts = oldTarget
		wslRefreshReadUnitFile = oldRead
		wslRefreshWriteUnitFile = oldWrite
		wslRefreshSystemctl = oldSystemctl
		wslRefreshRemoveFile = oldRemove
		restartNativeRuntime = oldRestart
	})
	storePath := windowsDeviceStorePath()
	if _, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "auto", DistroExplicit: true, Distro: "flashserver_ubuntu",
		ServiceName: "flashserver", Home: "/var/lib/flashserver/.flashcli",
		ConfigPath: "/etc/flashserver/config.json",
	}, &bytes.Buffer{}); err != nil {
		t.Fatalf("refreshDeviceID auto wsl: %v", err)
	}
	if nativeRestarts != 0 {
		t.Fatalf("auto WSL refresh took native path (%d restarts)", nativeRestarts)
	}
	if targetOS != "linux" || targetArch != "amd64" {
		t.Fatalf("WSL target facts = %q/%q, want linux/amd64", targetOS, targetArch)
	}
	want, err := device.Derive(refreshFactsB())
	if err != nil {
		t.Fatal(err)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != want.DeviceID || rec.Source != device.OriginManualRefresh {
		t.Fatalf("persisted refresh = %+v, ok=%v err=%v, want %s", rec, ok, err, want.DeviceID)
	}
}

func TestRefreshWSLDeviceIDSkipsUnchangedAndPreviews(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsA(), refreshFactsA())
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	var writes int
	oldRead := wslRefreshReadUnitFile
	oldWrite := wslRefreshWriteUnitFile
	oldSystemctl := wslRefreshSystemctl
	oldRemove := wslRefreshRemoveFile
	wslRefreshReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		calls = append(calls, "read")
		return []byte("[Service]\nEnvironment=FLASHCLI_DEVICE_ID=" + oldRec.DeviceID + "\n"), nil
	}
	wslRefreshWriteUnitFile = func(context.Context, Options, string, []byte) error {
		writes++
		return nil
	}
	wslRefreshSystemctl = func(_ context.Context, _ Options, name string, args ...string) error {
		calls = append(calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
		return nil
	}
	wslRefreshRemoveFile = func(context.Context, Options, string) error {
		calls = append(calls, "remove")
		return nil
	}
	t.Cleanup(func() {
		wslRefreshReadUnitFile = oldRead
		wslRefreshWriteUnitFile = oldWrite
		wslRefreshSystemctl = oldSystemctl
		wslRefreshRemoveFile = oldRemove
	})

	var previewOut bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "wsl", DistroExplicit: true, Distro: "flashserver_ubuntu",
		ServiceName: "flashserver", Home: "/var/lib/flashserver/.flashcli",
		ConfigPath: "/etc/flashserver/config.json", PreviewDeviceID: true,
	}, &previewOut); err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !strings.Contains(previewOut.String(), "DEVICE_ID_REFRESH changed=false") {
		t.Fatalf("preview output = %q", previewOut.String())
	}
	var out bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "wsl", DistroExplicit: true, Distro: "flashserver_ubuntu",
		ServiceName: "flashserver", Home: "/var/lib/flashserver/.flashcli",
		ConfigPath: "/etc/flashserver/config.json",
	}, &out); err != nil {
		t.Fatalf("unchanged refresh: %v", err)
	}
	if len(calls) != 0 || writes != 0 {
		t.Fatalf("unchanged WSL refresh touched unit/systemctl: calls=%v writes=%d", calls, writes)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != oldRec.DeviceID || rec.Source != device.OriginLegacyV1 {
		t.Fatalf("unchanged WSL record = %+v, ok=%v err=%v", rec, ok, err)
	}
	if !strings.Contains(out.String(), "DEVICE_ID_REFRESH changed=false") || !strings.Contains(out.String(), "unchanged") {
		t.Fatalf("unchanged output = %q", out.String())
	}
}

func TestRefreshWSLDeviceIDAgentManagedDefersRestart(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsA(), refreshFactsB())
	storePath := windowsDeviceStorePath()
	if _, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	}); err != nil {
		t.Fatal(err)
	}
	var calls []string
	oldRead := wslRefreshReadUnitFile
	oldWrite := wslRefreshWriteUnitFile
	oldSystemctl := wslRefreshSystemctl
	oldRemove := wslRefreshRemoveFile
	wslRefreshReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		return []byte("[Service]\nEnvironment=FLASHCLI_DEVICE_ID=flc_0123456789abcdef0123456789abcdef\n"), nil
	}
	wslRefreshWriteUnitFile = func(context.Context, Options, string, []byte) error { return nil }
	wslRefreshSystemctl = func(_ context.Context, _ Options, name string, args ...string) error {
		calls = append(calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
		return nil
	}
	wslRefreshRemoveFile = func(context.Context, Options, string) error { return nil }
	t.Cleanup(func() {
		wslRefreshReadUnitFile = oldRead
		wslRefreshWriteUnitFile = oldWrite
		wslRefreshSystemctl = oldSystemctl
		wslRefreshRemoveFile = oldRemove
	})
	var out bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "wsl", DistroExplicit: true, Distro: "flashserver_ubuntu",
		ServiceName: "flashserver", Home: "/var/lib/flashserver/.flashcli",
		ConfigPath: "/etc/flashserver/config.json", AgentManaged: true,
	}, &out); err != nil {
		t.Fatalf("refreshWSLDeviceID agent-managed: %v", err)
	}
	if len(calls) != 1 || calls[0] != "daemon-reload" {
		t.Fatalf("agent-managed WSL refresh calls = %v, want only daemon-reload", calls)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.Source != device.OriginManualRefresh {
		t.Fatalf("refresh record = %+v, ok=%v err=%v", rec, ok, err)
	}
}

func TestRefreshWSLDeviceIDUpdatesUnitAndRestartsOnlyContainedService(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsA(), refreshFactsB())
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	want, err := device.Derive(refreshFactsB())
	if err != nil {
		t.Fatal(err)
	}
	unitPath := "/etc/systemd/system/flashserver.service"
	oldUnit := "[Service]\nEnvironment=FLASHCLI_HOME=/var/lib/flashserver/.flashcli\nEnvironment=FLASHCLI_DEVICE_ID=" + oldRec.DeviceID + "\nExecStart=/usr/bin/flashserver\n"
	var writtenPath string
	var written []byte
	var calls []string
	var removed string
	oldRead := wslRefreshReadUnitFile
	oldWrite := wslRefreshWriteUnitFile
	oldSystemctl := wslRefreshSystemctl
	oldRemove := wslRefreshRemoveFile
	wslRefreshReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		return []byte(oldUnit), nil
	}
	wslRefreshWriteUnitFile = func(_ context.Context, _ Options, path string, data []byte) error {
		writtenPath, written = path, append([]byte(nil), data...)
		return nil
	}
	wslRefreshSystemctl = func(_ context.Context, _ Options, name string, args ...string) error {
		calls = append(calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
		return nil
	}
	wslRefreshRemoveFile = func(_ context.Context, _ Options, path string) error {
		removed = path
		return nil
	}
	t.Cleanup(func() {
		wslRefreshReadUnitFile = oldRead
		wslRefreshWriteUnitFile = oldWrite
		wslRefreshSystemctl = oldSystemctl
		wslRefreshRemoveFile = oldRemove
	})

	var out bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "wsl", Distro: "flashserver_ubuntu", ServiceName: "flashserver",
		Home: "/var/lib/flashserver/.flashcli", ConfigPath: "/etc/flashserver/config.json",
	}, &out); err != nil {
		t.Fatalf("refreshWSLDeviceID: %v", err)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok {
		t.Fatalf("read refreshed store: %+v %v %v", rec, ok, err)
	}
	if rec.DeviceID != want.DeviceID || rec.Source != device.OriginManualRefresh {
		t.Fatalf("refreshed record = %+v, want %s manual-refresh", rec, want.DeviceID)
	}
	if writtenPath != unitPath {
		t.Fatalf("written path = %q, want %q", writtenPath, unitPath)
	}
	if systemdUnitDeviceID(string(written)) != rec.DeviceID || strings.Contains(string(written), oldRec.DeviceID) {
		t.Fatalf("unit after refresh:\n%s", written)
	}
	if removed != "/var/lib/flashserver/.flashcli/flashserver/model-aliases.json" {
		t.Fatalf("alias cache removed path = %q", removed)
	}
	wantCalls := []string{"daemon-reload", "restart flashserver"}
	if len(calls) != len(wantCalls) || calls[0] != wantCalls[0] || calls[1] != wantCalls[1] {
		t.Fatalf("systemctl calls = %v, want %v", calls, wantCalls)
	}
	for _, call := range calls {
		if strings.Contains(call, "wsl") || strings.Contains(call, "terminate") {
			t.Fatalf("refresh must not restart WSL: %v", calls)
		}
	}
}

func TestRefreshWSLDeviceIDPreviewDoesNotMutateWhenChanged(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsA(), refreshFactsB())
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path:  storePath,
		Facts: refreshFactsA(),
	})
	if err != nil {
		t.Fatal(err)
	}
	oldRead := wslRefreshReadUnitFile
	oldWrite := wslRefreshWriteUnitFile
	oldSystemctl := wslRefreshSystemctl
	oldRemove := wslRefreshRemoveFile
	called := 0
	wslRefreshReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		called++
		return nil, nil
	}
	wslRefreshWriteUnitFile = func(context.Context, Options, string, []byte) error {
		called++
		return nil
	}
	wslRefreshSystemctl = func(context.Context, Options, string, ...string) error {
		called++
		return nil
	}
	wslRefreshRemoveFile = func(context.Context, Options, string) error {
		called++
		return nil
	}
	t.Cleanup(func() {
		wslRefreshReadUnitFile = oldRead
		wslRefreshWriteUnitFile = oldWrite
		wslRefreshSystemctl = oldSystemctl
		wslRefreshRemoveFile = oldRemove
	})
	var out bytes.Buffer
	if err := refreshDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "wsl", DistroExplicit: true, Distro: "flashserver_ubuntu",
		ServiceName: "flashserver", Home: "/var/lib/flashserver/.flashcli",
		ConfigPath: "/etc/flashserver/config.json", PreviewDeviceID: true,
	}, &out); err != nil {
		t.Fatalf("preview: %v", err)
	}
	if called != 0 {
		t.Fatalf("preview touched WSL/unit %d times", called)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != oldRec.DeviceID {
		t.Fatalf("preview changed store: %+v ok=%v err=%v", rec, ok, err)
	}
	if !strings.Contains(out.String(), "DEVICE_ID_REFRESH changed=true") {
		t.Fatalf("preview output = %q", out.String())
	}
}

func TestEnsureWindowsDeviceIdentityMigratesPreferredID(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	pinRefreshFacts(t, refreshFactsA(), refreshFactsA())
	const oldID = "flc_0123456789abcdef0123456789abcdef"
	result, err := ensureWindowsDeviceIdentity(context.Background(), "amd64", oldID, device.OriginMigratedUnitEnv)
	if err != nil {
		t.Fatal(err)
	}
	if result.DeviceID != oldID || result.Origin != device.OriginMigratedUnitEnv {
		t.Fatalf("migrated identity = %+v", result)
	}
	rec, ok, err := device.ReadStore(windowsDeviceStorePath())
	if err != nil || !ok || rec.DeviceID != oldID || rec.Source != device.OriginMigratedUnitEnv {
		t.Fatalf("stored migration = %+v, ok=%v err=%v", rec, ok, err)
	}
}

func TestRemoveWindowsDeviceIdentityFile(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	path := windowsDeviceStorePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"device_id":"flc_0123456789abcdef0123456789abcdef","source":"manual-refresh"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	removeWindowsDeviceIdentityFile()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("device identity file remained: %v", err)
	}
}
