//go:build linux

package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/device"
)

// withRoot fakes a root install and restores the real check afterwards.
func withRoot(t *testing.T) {
	t.Helper()
	old := geteuid
	geteuid = func() int { return 0 }
	t.Cleanup(func() { geteuid = old })
}

// fakeSystemctl puts a no-op systemctl first on PATH and returns its log file.
func fakeSystemctl(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

type linuxInstall struct {
	dir    string
	bin    string
	prefix string
	home   string
	config string
	opts   Options
}

func prepareLinuxInstall(t *testing.T) linuxInstall {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "assets")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flashserver", "flashserver-agent", "flashserver-setup"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	li := linuxInstall{
		dir:    dir,
		bin:    bin,
		prefix: filepath.Join(dir, "prefix"),
		home:   filepath.Join(dir, "home"),
		config: filepath.Join(dir, "etc", "flashserver", "config.json"),
	}
	// Tests pin the address instead of probing real ports.
	oldSelect := selectAddrLinux
	selectAddrLinux = func(addr string) (string, error) { return addr, nil }
	t.Cleanup(func() { selectAddrLinux = oldSelect })
	// Never touch the host group database from a unit test.
	oldLookup, oldCreate := lookupGroup, createGroup
	lookupGroup = func(name string) (*user.Group, error) {
		return nil, user.UnknownGroupError(name)
	}
	createGroup = func(string) error { return nil }
	t.Cleanup(func() {
		lookupGroup = oldLookup
		createGroup = oldCreate
	})
	li.opts = Options{
		Backend:     "native",
		BinDir:      bin,
		Prefix:      li.prefix,
		Home:        li.home,
		User:        "root",
		ServiceName: "flashserver-unittest",
		ConfigPath:  li.config,
		Addr:        "127.0.0.1:18790",
		Token:       "unit-token",
		NoService:   true,
	}
	return li
}

func TestInstallLinuxNoService(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	li.opts.LicenseCode = "  FH-LINUX-0001  "

	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	flashserverPath := filepath.Join(li.prefix, "bin", "flashserver")
	info, err := os.Stat(flashserverPath)
	if err != nil {
		t.Fatalf("missing %s: %v", flashserverPath, err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("flashserver mode = %v", info.Mode().Perm())
	}
	if !strings.Contains(out.String(), "service install skipped") {
		t.Fatalf("output missing NoService hint:\n%s", out.String())
	}

	blob, err := os.ReadFile(li.config)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(blob, &cfg); err != nil {
		t.Fatalf("config JSON: %v\n%s", err, blob)
	}
	if cfg["addr"] != "127.0.0.1:18790" || cfg["token"] != "unit-token" {
		t.Fatalf("config = %v", cfg)
	}
	if cfg["license_code"] != "FH-LINUX-0001" {
		t.Fatalf("license_code = %v", cfg["license_code"])
	}
	// Clients discover the selected port from this 0644 file.
	apiURL, err := os.ReadFile(filepath.Join(filepath.Dir(li.config), "api-url"))
	if err != nil {
		t.Fatalf("api-url: %v", err)
	}
	if strings.TrimSpace(string(apiURL)) != "http://127.0.0.1:18790" {
		t.Fatalf("api-url = %q", apiURL)
	}
	if _, ok := cfg["flashcli_bin"]; ok {
		t.Fatalf("flashserver package must not configure a bundled flashcli: %v", cfg["flashcli_bin"])
	}
	info, err = os.Stat(li.config)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %v (%v)", info, err)
	}

	env, err := os.ReadFile(filepath.Join(li.home, "mirror.env"))
	if err != nil {
		t.Fatalf("mirror.env: %v", err)
	}
	if !strings.Contains(string(env), "PIP_INDEX_URL=") || !strings.Contains(string(env), "FLASHCLI_USE_MIRROR=1") {
		t.Fatalf("mirror.env = %s", env)
	}
	store := filepath.Join(li.home, "flashserver", "device-id")
	rec, ok, err := device.ReadStore(store)
	if err != nil || !ok || !device.ValidID(rec.DeviceID) {
		t.Fatalf("persistent device identity = %+v, ok=%v, err=%v", rec, ok, err)
	}
	info, err = os.Stat(store)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("device identity mode = %v (%v)", info, err)
	}
}

func TestRefreshLinuxDeviceIDRestartsOnlyService(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	factsA := refreshFactsA()
	factsB := refreshFactsB()
	oldHost := deviceHostFacts
	deviceHostFacts = func(context.Context) device.Facts { return factsA }
	t.Cleanup(func() { deviceHostFacts = oldHost })
	li := prepareLinuxInstall(t)
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("install: %v", err)
	}
	store := filepath.Join(li.home, "flashserver", "device-id")
	before, ok, err := device.ReadStore(store)
	if err != nil || !ok {
		t.Fatalf("read initial identity: %+v %v %v", before, ok, err)
	}
	wantA, err := device.Derive(factsA)
	if err != nil || before.DeviceID != wantA.DeviceID {
		t.Fatalf("initial identity = %+v, want %s err=%v", before, wantA.DeviceID, err)
	}
	alias := filepath.Join(li.home, "flashserver", "model-aliases.json")
	if err := os.WriteFile(alias, []byte(`{"version":1,"models":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Clear the install log; refresh must only restart the service.
	if err := os.Remove(calls); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	deviceHostFacts = func(context.Context) device.Facts { return factsB }
	opts := li.opts
	opts.Action = "refresh-device-id"
	opts.RefreshDeviceID = true
	opts.ConfirmRefresh = true
	opts.NoService = false
	// The installed config records the real server home; refresh must use it
	// rather than a caller default --home.
	opts.Home = filepath.Join(t.TempDir(), "unrelated-home")
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("refresh: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(device.StorePathInHome(opts.Home)); !os.IsNotExist(err) {
		t.Fatalf("refresh wrote to the wrong home %s: %v", opts.Home, err)
	}
	wantB, err := device.Derive(factsB)
	if err != nil {
		t.Fatal(err)
	}
	after, ok, err := device.ReadStore(store)
	if err != nil || !ok {
		t.Fatalf("read refreshed identity: %+v %v %v", after, ok, err)
	}
	if after.DeviceID != wantB.DeviceID || after.Source != device.OriginManualRefresh {
		t.Fatalf("refreshed identity = %+v, want %s manual-refresh", after, wantB.DeviceID)
	}
	if _, err := os.Stat(alias); !os.IsNotExist(err) {
		t.Fatalf("alias cache not removed after refresh: %v", err)
	}
	if !strings.Contains(out.String(), "DEVICE_ID_REFRESH changed=true") {
		t.Fatalf("refresh output = %q", out.String())
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("systemctl log: %v", err)
	}
	if !strings.Contains(string(log), "restart flashserver-unittest") {
		t.Fatalf("refresh did not restart only the service: %s", log)
	}
	if strings.Contains(string(log), "daemon-reload") || strings.Contains(string(log), "disable") {
		t.Fatalf("refresh must not reload or restart other services: %s", log)
	}
}

func TestRefreshLinuxDeviceIDUnchangedAndPreviewSkipMutation(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	factsA := refreshFactsA()
	factsB := refreshFactsB()
	oldHost := deviceHostFacts
	deviceHostFacts = func(context.Context) device.Facts { return factsA }
	t.Cleanup(func() { deviceHostFacts = oldHost })
	li := prepareLinuxInstall(t)
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("install: %v", err)
	}
	store := filepath.Join(li.home, "flashserver", "device-id")
	before, ok, err := device.ReadStore(store)
	if err != nil || !ok {
		t.Fatalf("read initial identity: %+v %v %v", before, ok, err)
	}
	alias := filepath.Join(li.home, "flashserver", "model-aliases.json")
	if err := os.WriteFile(alias, []byte(`{"version":1,"models":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(calls); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	previewOpts := li.opts
	previewOpts.Action = "refresh-device-id"
	previewOpts.RefreshDeviceID = true
	previewOpts.PreviewDeviceID = true
	deviceHostFacts = func(context.Context) device.Facts { return factsB }
	var previewOut bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, previewOpts, &previewOut); err != nil {
		t.Fatalf("preview: %v\n%s", err, previewOut.String())
	}
	if !strings.Contains(previewOut.String(), "DEVICE_ID_REFRESH changed=true") {
		t.Fatalf("preview output = %q", previewOut.String())
	}
	rec, ok, err := device.ReadStore(store)
	if err != nil || !ok || rec.DeviceID != before.DeviceID || rec.Source != device.OriginLegacyV1 {
		t.Fatalf("preview changed identity = %+v, ok=%v err=%v", rec, ok, err)
	}
	if _, err := os.Stat(alias); err != nil {
		t.Fatalf("preview removed alias cache: %v", err)
	}
	if blob, err := os.ReadFile(calls); err == nil {
		t.Fatalf("preview invoked systemctl: %s", blob)
	} else if !os.IsNotExist(err) {
		t.Fatalf("check systemctl log: %v", err)
	}

	deviceHostFacts = func(context.Context) device.Facts { return factsA }
	opts := li.opts
	opts.Action = "refresh-device-id"
	opts.RefreshDeviceID = true
	opts.ConfirmRefresh = true
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("unchanged refresh: %v\n%s", err, out.String())
	}
	rec, ok, err = device.ReadStore(store)
	if err != nil || !ok || rec.DeviceID != before.DeviceID || rec.Source != device.OriginLegacyV1 {
		t.Fatalf("unchanged refresh changed identity = %+v, ok=%v err=%v", rec, ok, err)
	}
	if _, err := os.Stat(alias); err != nil {
		t.Fatalf("unchanged refresh removed alias cache: %v", err)
	}
	if blob, err := os.ReadFile(calls); err == nil {
		t.Fatalf("unchanged refresh invoked systemctl: %s", blob)
	} else if !os.IsNotExist(err) {
		t.Fatalf("check systemctl log: %v", err)
	}
	if !strings.Contains(out.String(), "DEVICE_ID_REFRESH changed=false") {
		t.Fatalf("unchanged output = %q", out.String())
	}
}

func TestInstallLinuxMigratesRunningDeviceID(t *testing.T) {
	const oldID = "flc_fedcba9876543210fedcba9876543210"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/device-info" || r.Header.Get("X-Flashcli-Token") != "old-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"device_id":"` + oldID + `"}`))
	}))
	defer srv.Close()
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	if err := os.MkdirAll(filepath.Dir(li.config), 0o755); err != nil {
		t.Fatal(err)
	}
	oldCfg, _ := json.Marshal(map[string]string{
		"addr":  strings.TrimPrefix(srv.URL, "http://"),
		"token": "old-token",
	})
	if err := os.WriteFile(li.config, oldCfg, 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	rec, ok, err := device.ReadStore(filepath.Join(li.home, "flashserver", "device-id"))
	if err != nil || !ok {
		t.Fatalf("read migrated identity: %+v %v %v", rec, ok, err)
	}
	if rec.DeviceID != oldID || rec.Source != device.OriginMigratedOldDaemon {
		t.Fatalf("migrated identity = %+v, want %s migrated-old-daemon", rec, oldID)
	}
}

func TestRefreshLinuxDeviceIDAgentManagedDefersRestart(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	factsA := refreshFactsA()
	factsB := refreshFactsB()
	oldHost := deviceHostFacts
	deviceHostFacts = func(context.Context) device.Facts { return factsA }
	t.Cleanup(func() { deviceHostFacts = oldHost })
	li := prepareLinuxInstall(t)
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("install: %v", err)
	}
	store := filepath.Join(li.home, "flashserver", "device-id")
	before, ok, err := device.ReadStore(store)
	if err != nil || !ok {
		t.Fatalf("read initial identity: %+v %v %v", before, ok, err)
	}
	if err := os.Remove(calls); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	deviceHostFacts = func(context.Context) device.Facts { return factsB }
	opts := li.opts
	opts.Action = "refresh-device-id"
	opts.RefreshDeviceID = true
	opts.ConfirmRefresh = true
	opts.AgentManaged = true
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if blob, err := os.ReadFile(calls); err == nil {
		t.Fatalf("agent-managed refresh invoked systemctl: %s", blob)
	} else if !os.IsNotExist(err) {
		t.Fatalf("check systemctl log: %v", err)
	}
	wantB, err := device.Derive(factsB)
	if err != nil {
		t.Fatal(err)
	}
	after, ok, err := device.ReadStore(store)
	if err != nil || !ok || after.DeviceID != wantB.DeviceID || after.Source != device.OriginManualRefresh {
		t.Fatalf("refreshed identity = %+v, want %s manual-refresh, old=%s, err=%v", after, wantB.DeviceID, before.DeviceID, err)
	}
}

func TestUninstallLinuxKeepsModelData(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	li := prepareLinuxInstall(t)

	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("install: %v", err)
	}

	opts := li.opts
	opts.Uninstall = true
	opts.RemoveCLI = true
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(li.config); !os.IsNotExist(err) {
		t.Fatalf("config still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(li.prefix, "bin", "flashserver")); !os.IsNotExist(err) {
		t.Fatalf("flashserver still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(li.home, "mirror.env")); err != nil {
		t.Fatalf("model data was not kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(li.home, "flashserver", "device-id")); err != nil {
		t.Fatalf("device identity was not kept by non-purge uninstall: %v", err)
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("systemctl log: %v", err)
	}
	if !strings.Contains(string(log), "disable --now flashserver-unittest") {
		t.Fatalf("systemctl calls = %s", log)
	}
}

func TestUninstallLinuxPurgeRemovesDeviceIdentity(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("install: %v", err)
	}
	store := filepath.Join(li.home, "flashserver", "device-id")
	if _, err := os.Stat(store); err != nil {
		t.Fatalf("identity after install: %v", err)
	}
	opts := li.opts
	opts.Uninstall = true
	opts.PurgeModels = true
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(store); !os.IsNotExist(err) {
		t.Fatalf("purge kept device identity: %v", err)
	}
}

func TestLinuxServiceControlWritesMarker(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	marker := filepath.Join(t.TempDir(), "autostart")
	oldMarker := autostartMarker
	autostartMarker = marker
	t.Cleanup(func() { autostartMarker = oldMarker })

	li := prepareLinuxInstall(t)
	env := Env{OS: "linux", Arch: "amd64"}

	run := func(mutate func(*Options), wantMarker string) string {
		t.Helper()
		opts := li.opts
		mutate(&opts)
		var out bytes.Buffer
		if err := Run(context.Background(), env, opts, &out); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		blob, err := os.ReadFile(marker)
		if err != nil {
			t.Fatalf("marker: %v", err)
		}
		if strings.TrimSpace(string(blob)) != wantMarker {
			t.Fatalf("marker = %q, want %q", blob, wantMarker)
		}
		return out.String()
	}

	run(func(o *Options) { o.StopService = true }, "disabled")
	run(func(o *Options) { o.EnableAutostart = true }, "enabled")
	run(func(o *Options) { o.DisableAutostart = true }, "disabled")
	out := run(func(o *Options) { o.StartService = true }, "enabled")
	if !strings.Contains(out, "Console:") {
		t.Fatalf("start output = %s", out)
	}

	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("systemctl log: %v", err)
	}
	for _, want := range []string{
		"disable --now flashserver-unittest",
		"enable flashserver-unittest",
		"disable flashserver-unittest",
		"enable --now flashserver-unittest",
		"reset-failed flashserver-unittest",
	} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("systemctl calls missing %q:\n%s", want, log)
		}
	}
}

func TestInstallLinuxAgentNoService(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	li.opts.Agent = true
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	path := filepath.Join(li.prefix, "bin", "flashserver-agent")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("missing agent %s: %v", path, err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("agent mode = %v", info.Mode().Perm())
	}
}

func TestRepairUsesLocalBinaries(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	opts := li.opts
	opts.Action = "repair"
	opts.NoService = true
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("repair: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(li.prefix, "bin", "flashserver")); err != nil {
		t.Fatalf("runtime missing after repair: %v", err)
	}
}

func TestInstallLinuxReusesConfiguredPort(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	li.opts.NoService = true
	li.opts.Addr = "127.0.0.1:8790"

	var requested string
	selectAddrLinux = func(addr string) (string, error) {
		requested = addr
		return addr, nil
	}
	if err := os.MkdirAll(filepath.Dir(li.config), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := `{"addr":"127.0.0.1:28790","license_code":"FH-PRESERVED-0001"}`
	if err := os.WriteFile(li.config, []byte(prev), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	if requested != "127.0.0.1:28790" {
		t.Fatalf("probed %q, want the port from the existing config", requested)
	}
	blob, err := os.ReadFile(li.config)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(blob, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["addr"] != "127.0.0.1:28790" {
		t.Fatalf("config addr = %v, want the reused port", cfg["addr"])
	}
	if cfg["license_code"] != "FH-PRESERVED-0001" {
		t.Fatalf("license_code = %v, want the existing config value preserved", cfg["license_code"])
	}
}

func TestInstallLinuxSystemdService(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	li.opts.NoService = false
	li.opts.Agent = true
	li.opts.AgentServiceName = "flashserver-agent-unittest"
	li.opts.AgentControlFile = filepath.Join(t.TempDir(), "control.json")

	unitDir := filepath.Join(t.TempDir(), "systemd")
	oldUnitDir := systemdUnitDir
	systemdUnitDir = unitDir
	t.Cleanup(func() { systemdUnitDir = oldUnitDir })

	oldAvailable := systemdAvailable
	systemdAvailable = func() bool { return true }
	t.Cleanup(func() { systemdAvailable = oldAvailable })

	marker := filepath.Join(t.TempDir(), "autostart")
	oldMarker := autostartMarker
	autostartMarker = marker
	t.Cleanup(func() { autostartMarker = oldMarker })

	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer health.Close()
	li.opts.Addr = health.Listener.Addr().String()

	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	for _, name := range []string{"flashserver-unittest.service", "flashserver-agent-unittest.service"} {
		if _, err := os.Stat(filepath.Join(unitDir, name)); err != nil {
			t.Fatalf("missing unit %s: %v\n%s", name, err, out.String())
		}
	}
	// The agent must follow the final port, not the pre-selection default.
	agentUnit, err := os.ReadFile(filepath.Join(unitDir, "flashserver-agent-unittest.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agentUnit), "--api-url http://"+li.opts.Addr) {
		t.Fatalf("agent unit does not use %s:\n%s", li.opts.Addr, agentUnit)
	}
	if !strings.Contains(string(agentUnit), "--control-file-mode 0640") ||
		!strings.Contains(string(agentUnit), "--control-file-group flashcli") {
		t.Fatalf("agent unit does not restrict the control file:\n%s", agentUnit)
	}
	if strings.Contains(string(agentUnit), "unit-token") {
		t.Fatalf("agent unit leaks the API token:\n%s", agentUnit)
	}
	blob, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(blob)) != "enabled" {
		t.Fatalf("autostart marker = %q, %v", blob, err)
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"daemon-reload",
		"enable flashserver-unittest",
		"restart flashserver-unittest",
		"enable flashserver-agent-unittest",
		"restart flashserver-agent-unittest",
	} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("systemctl calls missing %q:\n%s", want, log)
		}
	}
}

func TestChownHomeValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := chownHome(dir, "root"); err != nil {
		t.Fatalf("root chown: %v", err)
	}
	if err := chownHome(dir, "definitely-no-such-user-xyz"); err == nil {
		t.Fatal("expected an error for an unknown user")
	}
}
