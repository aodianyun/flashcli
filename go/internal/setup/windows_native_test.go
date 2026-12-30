package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/device"
)

func writeNativePayload(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{
		"flashserver-windows-amd64.exe",
		"flashserver-agent-windows-amd64.exe",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("stub-"+name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestNormalizeNativeWindowsOptions(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "flashcli-home")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_HOME", home)
	opts := normalizeOptions(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Backend: "auto"})
	if opts.Prefix != filepath.Join(local, "Programs", "flashcli-server") {
		t.Fatalf("Prefix = %q", opts.Prefix)
	}
	if opts.ConfigPath != filepath.Join(local, "flashcli-desktop", "config.json") {
		t.Fatalf("ConfigPath = %q", opts.ConfigPath)
	}
	if opts.Home != home {
		t.Fatalf("Home = %q, want %q", opts.Home, home)
	}
	if opts.AgentControlFile != filepath.Join(local, "flashcli-desktop", "agent", "control.json") {
		t.Fatalf("AgentControlFile = %q", opts.AgentControlFile)
	}
	if opts.LockPath != filepath.Join(home, "runtime.lock") {
		t.Fatalf("LockPath = %q", opts.LockPath)
	}
}

func TestNativeWindowsFreshHomeDefaultsToProgramDirectory(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_HOME", "")
	opts := normalizeOptions(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Backend: "native", Prefix: filepath.Join(local, "Programs", "flashcli-server")})
	if opts.Home != opts.Prefix {
		t.Fatalf("fresh Home = %q, want program directory %q", opts.Home, opts.Prefix)
	}
}

func TestNativeWindowsUpgradeInheritsLegacyHomeFromConfig(t *testing.T) {
	local := t.TempDir()
	oldHome := filepath.Join(t.TempDir(), "old-home")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_HOME", "")
	state := filepath.Join(local, "flashcli-desktop")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"log_dir": filepath.Join(oldHome, "logs", "serve")}
	blob, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(state, "config.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	opts := normalizeOptions(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Backend: "native", Prefix: filepath.Join(local, "Programs", "flashcli-server")})
	if opts.Home != oldHome {
		t.Fatalf("upgrade Home = %q, want inherited %q", opts.Home, oldHome)
	}
	// A new install records the chosen home; later upgrades keep it even if the
	// legacy config is rewritten.
	if err := recordNativeWindowsServerHome(oldHome); err != nil {
		t.Fatal(err)
	}
	opts = normalizeOptions(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Backend: "native", Prefix: filepath.Join(local, "Programs", "flashcli-server")})
	if opts.Home != oldHome {
		t.Fatalf("recorded Home = %q, want %q", opts.Home, oldHome)
	}
}

func TestNativePurgeWhenHomeIsProgramDirectoryKeepsBinaries(t *testing.T) {
	prefix := t.TempDir()
	for _, name := range []string{"flashserver.exe", filepath.Join("payload", "setup.exe"), filepath.Join("models", "weights.bin"), filepath.Join("logs", "serve.log"), "mirror.env"} {
		p := filepath.Join(prefix, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := &bytes.Buffer{}
	i := installer{out: out}
	removeNativeServerData(&i, prefix)
	for _, keep := range []string{"flashserver.exe", filepath.Join("payload", "setup.exe")} {
		if _, err := os.Stat(filepath.Join(prefix, keep)); err != nil {
			t.Fatalf("purge removed program file %s: %v", keep, err)
		}
	}
	for _, gone := range []string{"models", "logs", "mirror.env"} {
		if _, err := os.Stat(filepath.Join(prefix, gone)); !os.IsNotExist(err) {
			t.Fatalf("purge kept %s: %v", gone, err)
		}
	}
}

func TestNativeWindowsPlanAndAssets(t *testing.T) {
	payload := writeNativePayload(t)
	out := &bytes.Buffer{}
	if err := CheckAssets(Env{OS: "windows", Arch: "amd64"}, Options{
		Action: "install", Backend: "native", BinDir: payload, Agent: true,
	}, out); err != nil {
		t.Fatalf("CheckAssets: %v", err)
	}
	if !strings.Contains(out.String(), "assets ok") {
		t.Fatalf("CheckAssets output = %q", out.String())
	}
	// A no-service install does not require the agent payload.
	onlyCLI := t.TempDir()
	for _, name := range []string{"flashserver-windows-amd64.exe"} {
		if err := os.WriteFile(filepath.Join(onlyCLI, name), []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckAssets(Env{OS: "windows", Arch: "amd64"}, Options{
		Action: "install", Backend: "native", BinDir: onlyCLI, NoService: true,
	}, &bytes.Buffer{}); err != nil {
		t.Fatalf("CheckAssets no-service: %v", err)
	}
}

func TestInstallWindowsNativeNoService(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	prefix := filepath.Join(t.TempDir(), "prefix")
	payload := writeNativePayload(t)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_HOME", home)
	oldReadFlavors := readInstalledWindowsFlavors
	readInstalledWindowsFlavors = func() (windowsFlavorState, error) { return windowsFlavorState{}, nil }
	t.Cleanup(func() { readInstalledWindowsFlavors = oldReadFlavors })
	// Port probing is covered by the selectAddr tests; pin the install layout
	// so this test does not depend on which ports the host has free.
	oldSelectAddr := selectAddr
	selectAddr = func(addr string) (string, error) { return addr, nil }
	t.Cleanup(func() { selectAddr = oldSelectAddr })
	out := &bytes.Buffer{}
	err := Run(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Action: "install", Backend: "native", BinDir: payload,
		Prefix: prefix, Home: home, NoService: true, Addr: "127.0.0.1:18790",
		LicenseCode: "  FH-WINDOWS-0001  ",
	}, out)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	for _, name := range []string{"flashserver.exe"} {
		if info, err := os.Stat(filepath.Join(prefix, name)); err != nil || info.IsDir() {
			t.Fatalf("installed %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(prefix, "flashcli.exe")); !os.IsNotExist(err) {
		t.Fatalf("bundled flashcli.exe must not be installed: %v", err)
	}
	cfgPath := filepath.Join(local, "flashcli-desktop", "config.json")
	blob, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(blob, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["addr"] != "127.0.0.1:18790" {
		t.Fatalf("addr = %v", cfg["addr"])
	}
	if _, ok := cfg["flashcli_bin"]; ok {
		t.Fatalf("native config must not contain flashcli_bin: %v", cfg["flashcli_bin"])
	}
	if cfg["license_code"] != "FH-WINDOWS-0001" {
		t.Fatalf("license_code = %v", cfg["license_code"])
	}
	if api, _ := os.ReadFile(filepath.Join(local, "flashcli-desktop", "api-url.txt")); !strings.Contains(string(api), "18790") {
		t.Fatalf("api-url = %q", api)
	}
	if _, err := os.Stat(filepath.Join(home, "mirror.env")); err != nil {
		t.Fatalf("mirror.env: %v", err)
	}
}

func TestInstallWindowsNativeMigratesRunningDeviceID(t *testing.T) {
	const oldID = "flc_0123456789abcdef0123456789abcdef"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/device-info" || r.Header.Get("X-Flashcli-Token") != "old-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"device_id":"` + oldID + `"}`))
	}))
	defer srv.Close()

	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	prefix := filepath.Join(t.TempDir(), "prefix")
	payload := writeNativePayload(t)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	oldReadFlavors := readInstalledWindowsFlavors
	readInstalledWindowsFlavors = func() (windowsFlavorState, error) { return windowsFlavorState{}, nil }
	t.Cleanup(func() { readInstalledWindowsFlavors = oldReadFlavors })
	oldSelectAddr := selectAddr
	selectAddr = func(addr string) (string, error) { return addr, nil }
	t.Cleanup(func() { selectAddr = oldSelectAddr })
	stateDir := filepath.Join(local, "flashcli-desktop")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldCfg, _ := json.Marshal(map[string]string{
		"addr":  strings.TrimPrefix(srv.URL, "http://"),
		"token": "old-token",
	})
	if err := os.WriteFile(filepath.Join(stateDir, "config.json"), oldCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	out := &bytes.Buffer{}
	if err := Run(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Action: "install", Backend: "native", BinDir: payload,
		Prefix: prefix, Home: home, NoService: true, Addr: "127.0.0.1:18790",
	}, out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	rec, ok, err := device.ReadStore(filepath.Join(stateDir, "device-id"))
	if err != nil || !ok {
		t.Fatalf("read migrated identity: %+v %v %v", rec, ok, err)
	}
	if rec.DeviceID != oldID || rec.Source != device.OriginMigratedOldDaemon {
		t.Fatalf("migrated identity = %+v, want %s migrated-old-daemon", rec, oldID)
	}
}

func TestInstallWindowsNativeAgentManagedSkipsAgentAndHealth(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	prefix := filepath.Join(t.TempDir(), "prefix")
	payload := t.TempDir()
	for _, name := range []string{"flashserver-windows-amd64.exe"} {
		if err := os.WriteFile(filepath.Join(payload, name), []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("FLASHCLI_HOME", home)
	oldReadFlavors := readInstalledWindowsFlavors
	readInstalledWindowsFlavors = func() (windowsFlavorState, error) { return windowsFlavorState{}, nil }
	t.Cleanup(func() { readInstalledWindowsFlavors = oldReadFlavors })
	out := &bytes.Buffer{}
	err := Run(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Action: "install", Backend: "native", BinDir: payload, AgentManaged: true,
		Prefix: prefix, Home: home, Addr: "127.0.0.1:18791",
	}, out)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	for _, name := range []string{"flashserver.exe"} {
		if _, err := os.Stat(filepath.Join(prefix, name)); err != nil {
			t.Fatalf("installed %s: %v", name, err)
		}
	}
	stateAgent := filepath.Join(local, "flashcli-desktop", "agent")
	if _, err := os.Stat(filepath.Join(stateAgent, "flashserver-agent.exe")); !os.IsNotExist(err) {
		t.Fatalf("agent-managed install replaced the Agent binary: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateAgent, "control.json")); !os.IsNotExist(err) {
		t.Fatalf("agent-managed install started the Agent: %v", err)
	}
	marker, err := os.ReadFile(filepath.Join(home, "flashserver", "autostart"))
	if err != nil {
		t.Fatalf("autostart marker: %v", err)
	}
	if strings.TrimSpace(string(marker)) != "enabled" {
		t.Fatalf("autostart marker = %q", marker)
	}
}

func TestPurgeNativeClientSettingsKeepsLogs(t *testing.T) {
	local := t.TempDir()
	state := filepath.Join(local, "flashcli-desktop")
	for _, name := range []string{
		"settings.json", "config.json", "api-url.txt", "distro.txt",
		"logs/setup.log", "agent/flashserver-agent.exe",
		"agent/control.json", "agent/logs/flashserver.log",
	} {
		p := filepath.Join(state, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeNativeAgentState(filepath.Join(state, "agent"))
	if _, err := os.Stat(filepath.Join(state, "agent", "flashserver-agent.exe")); !os.IsNotExist(err) {
		t.Fatalf("agent binary was not removed before purge: %v", err)
	}
	purgeNativeClientSettings(&installer{out: &bytes.Buffer{}}, state)
	for _, gone := range []string{"settings.json", "config.json", "api-url.txt"} {
		if _, err := os.Stat(filepath.Join(state, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s was not removed: %v", gone, err)
		}
	}
	for _, kept := range []string{
		"logs/setup.log", "distro.txt", "agent/logs/flashserver.log",
	} {
		if _, err := os.Stat(filepath.Join(state, kept)); err != nil {
			t.Fatalf("%s was not preserved: %v", kept, err)
		}
	}
}

func TestStopNativeDaemonFromStateIgnoresStalePID(t *testing.T) {
	state := t.TempDir()
	pidFile := filepath.Join(state, "flashserver.pid")
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := matchesNativeExecutable
	matchesNativeExecutable = func(pid int, expected string) (bool, error) {
		if pid != os.Getpid() {
			t.Fatalf("matcher pid = %d, want recorded pid %d", pid, os.Getpid())
		}
		return false, nil
	}
	t.Cleanup(func() { matchesNativeExecutable = old })
	stopNativeDaemonFromState(state, Options{Prefix: filepath.Join(t.TempDir(), "missing-prefix")})
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatalf("stale PID file was not cleared: %v", err)
	}
}

func TestWindowsProcessStopScriptWaitsForTerminatedImage(t *testing.T) {
	script := windowsProcessStopScript("flashserver-agent.exe", `C:\state\agent`)
	for _, want := range []string{
		"Name='flashserver-agent.exe'",
		"Stop-Process -Id $p.Id -Force",
		"$p.WaitForExit(10000)",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("stop script does not contain %q: %s", want, script)
		}
	}
}
