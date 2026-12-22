package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeNativePayload(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{
		"flashcli-windows-amd64.exe",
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
	for _, name := range []string{"flashcli-windows-amd64.exe", "flashserver-windows-amd64.exe"} {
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
	for _, name := range []string{"flashcli.exe", "flashserver.exe"} {
		if info, err := os.Stat(filepath.Join(prefix, name)); err != nil || info.IsDir() {
			t.Fatalf("installed %s: %v", name, err)
		}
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
	if cfg["flashcli_bin"] != filepath.Join(prefix, "flashcli.exe") {
		t.Fatalf("flashcli_bin = %v", cfg["flashcli_bin"])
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

func TestInstallWindowsNativeAgentManagedSkipsAgentAndHealth(t *testing.T) {
	local := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	prefix := filepath.Join(t.TempDir(), "prefix")
	payload := t.TempDir()
	for _, name := range []string{"flashcli-windows-amd64.exe", "flashserver-windows-amd64.exe"} {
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
	for _, name := range []string{"flashcli.exe", "flashserver.exe"} {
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
