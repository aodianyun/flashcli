//go:build windows

package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
	out := &bytes.Buffer{}
	err := Run(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
		Action: "install", Backend: "native", BinDir: payload,
		Prefix: prefix, Home: home, NoService: true, Addr: "127.0.0.1:18790",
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
	if api, _ := os.ReadFile(filepath.Join(local, "flashcli-desktop", "api-url.txt")); !strings.Contains(string(api), "18790") {
		t.Fatalf("api-url = %q", api)
	}
	if _, err := os.Stat(filepath.Join(home, "mirror.env")); err != nil {
		t.Fatalf("mirror.env: %v", err)
	}
}

func TestPurgeNativeClientSettingsKeepsLogs(t *testing.T) {
	local := t.TempDir()
	state := filepath.Join(local, "flashcli-desktop")
	for _, name := range []string{"settings.json", "config.json", "api-url.txt", "logs/setup.log"} {
		p := filepath.Join(state, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	purgeNativeClientSettings(&installer{out: &bytes.Buffer{}}, state)
	for _, gone := range []string{"settings.json", "config.json", "api-url.txt"} {
		if _, err := os.Stat(filepath.Join(state, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s was not removed: %v", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(state, "logs", "setup.log")); err != nil {
		t.Fatalf("setup.log was not preserved: %v", err)
	}
}
