package setup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/device"
)

func TestResetDeviceIDRequiresConfirmation(t *testing.T) {
	err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, Options{
		Action:        "reset-device-id",
		ResetDeviceID: true,
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("confirmation error = %v", err)
	}
}

func TestResetDeviceIDRejectsEnvOverride(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	storePath := windowsDeviceStorePath()
	old, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path: storePath,
		Facts: device.Facts{
			Host:       device.HostUUID{Value: "host", Source: "smbios"},
			CPUModel:   "cpu",
			GPUModel:   "xelp-ze-windows-x86_64",
			Integrated: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_DEVICE_ID", "flc_custom_override")
	if err := resetDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{Backend: "native", Home: t.TempDir()}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "FLASHCLI_DEVICE_ID") {
		t.Fatalf("env override reset error = %v", err)
	}
	stored, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || stored.DeviceID != old.DeviceID {
		t.Fatalf("env override reset changed store: %+v, ok=%v err=%v (old %s)", stored, ok, err, old.DeviceID)
	}
}

func TestResetNativeWindowsDeviceID(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path: storePath,
		Facts: device.Facts{
			Host:       device.HostUUID{Value: "host", Source: "smbios"},
			CPUModel:   "cpu",
			GPUModel:   "xelp-ze-windows-x86_64",
			Integrated: true,
		},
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

	var out bytes.Buffer
	if err := resetDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: home, ServiceName: "flashserver",
	}, &out); err != nil {
		t.Fatalf("resetNativeWindowsDeviceID: %v\n%s", err, out.String())
	}
	if restarted != 1 {
		t.Fatalf("restart calls = %d, want 1", restarted)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok {
		t.Fatalf("read reset store: %+v %v %v", rec, ok, err)
	}
	if rec.DeviceID == oldRec.DeviceID || rec.Source != device.OriginManualReset {
		t.Fatalf("reset record = %+v, old=%s", rec, oldRec.DeviceID)
	}
	if _, err := os.Stat(alias); !os.IsNotExist(err) {
		t.Fatalf("alias cache not removed: %v", err)
	}
	if !strings.Contains(out.String(), "Device identity reset") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestResetNativeWindowsDeviceIDAgentManagedDefersRestart(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	storePath := windowsDeviceStorePath()
	if _, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path: storePath,
		Facts: device.Facts{
			Host:       device.HostUUID{Value: "host", Source: "smbios"},
			CPUModel:   "cpu",
			GPUModel:   "xelp-ze-windows-x86_64",
			Integrated: true,
		},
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
	if err := resetDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "native", Home: t.TempDir(), AgentManaged: true,
	}, &out); err != nil {
		t.Fatal(err)
	}
	if restarted != 0 {
		t.Fatalf("agent-managed reset restarted via Agent %d times", restarted)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.Source != device.OriginManualReset {
		t.Fatalf("reset record = %+v, ok=%v err=%v", rec, ok, err)
	}
}

func TestResetDeviceIDAutoSelectsInstalledWSLFlavor(t *testing.T) {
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
	oldRead := wslResetReadUnitFile
	oldWrite := wslResetWriteUnitFile
	oldSystemctl := wslResetSystemctl
	oldRemove := wslResetRemoveFile
	oldRestart := restartNativeRuntime
	wslResetReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		return []byte("[Service]\nEnvironment=FLASHCLI_DEVICE_ID=flc_0123456789abcdef0123456789abcdef\n"), nil
	}
	wslResetWriteUnitFile = func(context.Context, Options, string, []byte) error { return nil }
	wslResetSystemctl = func(context.Context, Options, string, ...string) error { return nil }
	wslResetRemoveFile = func(context.Context, Options, string) error { return nil }
	nativeRestarts := 0
	restartNativeRuntime = func(context.Context, Options) error {
		nativeRestarts++
		return nil
	}
	t.Cleanup(func() {
		wslResetReadUnitFile = oldRead
		wslResetWriteUnitFile = oldWrite
		wslResetSystemctl = oldSystemctl
		wslResetRemoveFile = oldRemove
		restartNativeRuntime = oldRestart
	})
	if err := resetDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "auto", DistroExplicit: true, Distro: "flashserver_ubuntu",
		ServiceName: "flashserver", Home: "/var/lib/flashserver/.flashcli",
		ConfigPath: "/etc/flashserver/config.json",
	}, &bytes.Buffer{}); err != nil {
		t.Fatalf("resetDeviceID auto wsl: %v", err)
	}
	if nativeRestarts != 0 {
		t.Fatalf("auto WSL reset took native path (%d restarts)", nativeRestarts)
	}
	rec, ok, err := device.ReadStore(windowsDeviceStorePath())
	if err != nil || !ok || rec.Source != device.OriginManualReset {
		t.Fatalf("persisted reset = %+v, ok=%v err=%v", rec, ok, err)
	}
}

func TestEnsureWindowsDeviceIdentityMigratesPreferredID(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("FLASHCLI_DEVICE_ID", "")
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
	if err := os.WriteFile(path, []byte(`{"version":1,"device_id":"flc_0123456789abcdef0123456789abcdef","source":"manual-reset"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	removeWindowsDeviceIdentityFile()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("device identity file remained: %v", err)
	}
}

func TestResetWSLDeviceIDAgentManagedDefersRestart(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	storePath := windowsDeviceStorePath()
	if _, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path: storePath,
		Facts: device.Facts{
			Host:       device.HostUUID{Value: "host", Source: "smbios"},
			CPUModel:   "cpu",
			GPUModel:   "xelp-ze-linux-x86_64",
			Integrated: true,
		},
	}); err != nil {
		t.Fatal(err)
	}
	var calls []string
	oldRead := wslResetReadUnitFile
	oldWrite := wslResetWriteUnitFile
	oldSystemctl := wslResetSystemctl
	oldRemove := wslResetRemoveFile
	wslResetReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		return []byte("[Service]\nEnvironment=FLASHCLI_DEVICE_ID=flc_0123456789abcdef0123456789abcdef\n"), nil
	}
	wslResetWriteUnitFile = func(context.Context, Options, string, []byte) error { return nil }
	wslResetSystemctl = func(_ context.Context, _ Options, name string, args ...string) error {
		calls = append(calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
		return nil
	}
	wslResetRemoveFile = func(context.Context, Options, string) error { return nil }
	t.Cleanup(func() {
		wslResetReadUnitFile = oldRead
		wslResetWriteUnitFile = oldWrite
		wslResetSystemctl = oldSystemctl
		wslResetRemoveFile = oldRemove
	})
	var out bytes.Buffer
	if err := resetDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "wsl", DistroExplicit: true, Distro: "flashserver_ubuntu",
		ServiceName: "flashserver", Home: "/var/lib/flashserver/.flashcli",
		ConfigPath: "/etc/flashserver/config.json", AgentManaged: true,
	}, &out); err != nil {
		t.Fatalf("resetWSLDeviceID agent-managed: %v", err)
	}
	if len(calls) != 1 || calls[0] != "daemon-reload" {
		t.Fatalf("agent-managed WSL reset calls = %v, want only daemon-reload", calls)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.Source != device.OriginManualReset {
		t.Fatalf("reset record = %+v, ok=%v err=%v", rec, ok, err)
	}
}

func TestResetWSLDeviceIDUpdatesUnitAndRestartsOnlyContainedService(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	storePath := windowsDeviceStorePath()
	oldRec, err := device.EnsureIdentity(context.Background(), device.EnsureOptions{
		Path: storePath,
		Facts: device.Facts{
			Host:       device.HostUUID{Value: "host", Source: "smbios"},
			CPUModel:   "cpu",
			GPUModel:   "xelp-ze-linux-x86_64",
			Integrated: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	unitPath := "/etc/systemd/system/flashserver.service"
	oldUnit := "[Service]\nEnvironment=FLASHCLI_HOME=/var/lib/flashserver/.flashcli\nEnvironment=FLASHCLI_DEVICE_ID=" + oldRec.DeviceID + "\nExecStart=/usr/bin/flashserver\n"
	var writtenPath string
	var written []byte
	var calls []string
	var removed string
	oldRead := wslResetReadUnitFile
	oldWrite := wslResetWriteUnitFile
	oldSystemctl := wslResetSystemctl
	oldRemove := wslResetRemoveFile
	wslResetReadUnitFile = func(context.Context, Options, string, ...string) ([]byte, error) {
		return []byte(oldUnit), nil
	}
	wslResetWriteUnitFile = func(_ context.Context, _ Options, path string, data []byte) error {
		writtenPath, written = path, append([]byte(nil), data...)
		return nil
	}
	wslResetSystemctl = func(_ context.Context, _ Options, name string, args ...string) error {
		calls = append(calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
		return nil
	}
	wslResetRemoveFile = func(_ context.Context, _ Options, path string) error {
		removed = path
		return nil
	}
	t.Cleanup(func() {
		wslResetReadUnitFile = oldRead
		wslResetWriteUnitFile = oldWrite
		wslResetSystemctl = oldSystemctl
		wslResetRemoveFile = oldRemove
	})

	var out bytes.Buffer
	if err := resetDeviceID(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Backend: "wsl", Distro: "flashserver_ubuntu", ServiceName: "flashserver",
		Home: "/var/lib/flashserver/.flashcli", ConfigPath: "/etc/flashserver/config.json",
	}, &out); err != nil {
		t.Fatalf("resetWSLDeviceID: %v", err)
	}
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok {
		t.Fatalf("read reset store: %+v %v %v", rec, ok, err)
	}
	if rec.DeviceID == oldRec.DeviceID || rec.Source != device.OriginManualReset {
		t.Fatalf("reset record = %+v, old=%s", rec, oldRec.DeviceID)
	}
	if writtenPath != unitPath {
		t.Fatalf("written path = %q, want %q", writtenPath, unitPath)
	}
	if systemdUnitDeviceID(string(written)) != rec.DeviceID || strings.Contains(string(written), oldRec.DeviceID) {
		t.Fatalf("unit after reset:\n%s", written)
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
			t.Fatalf("reset must not restart WSL: %v", calls)
		}
	}
}
