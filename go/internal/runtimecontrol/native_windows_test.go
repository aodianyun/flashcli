//go:build windows

package runtimecontrol

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildStubServer(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "stub-flashserver.exe")
	cmd := exec.Command("go", "build", "-o", out, "./testdata/stub_server")
	if combined, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build stub server: %v\n%s", err, combined)
	}
	return out
}

func TestNativeAdapterLifecycle(t *testing.T) {
	bin := buildStubServer(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	state := filepath.Join(dir, "state")
	cfg := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfg, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	adapter, err := NewNativeAdapter(NativeAdapterOptions{
		FlashserverBin: bin,
		ConfigPath:     cfg,
		StateDir:       state,
		Home:           home,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	installed, err := adapter.Installed(ctx)
	if err != nil || !installed {
		t.Fatalf("Installed = %v, %v", installed, err)
	}
	if active, err := adapter.Active(ctx); err != nil || active {
		t.Fatalf("Fresh Active = %v, %v", active, err)
	}
	if err := adapter.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		active, err := adapter.Active(ctx)
		if err == nil && active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("adapter did not report active: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Start is idempotent while the daemon is alive.
	if err := adapter.Start(ctx); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	var logs string
	deadline = time.Now().Add(5 * time.Second)
	for {
		logs, err = adapter.Logs(ctx, 20)
		if err == nil && strings.Contains(logs, "stub flashserver started") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Logs = %q, %v", logs, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := adapter.Restart(ctx); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if active, err := adapter.Active(ctx); err == nil && active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("adapter not active after restart")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := adapter.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if active, err := adapter.Active(ctx); err != nil || active {
		t.Fatalf("Active after Stop = %v, %v", active, err)
	}
	if _, err := os.Stat(filepath.Join(state, "flashserver.pid")); !os.IsNotExist(err) {
		t.Fatalf("pid file remains after stop: %v", err)
	}

	// Autostart marker lives under FLASHCLI_HOME/flashserver and is honored by
	// StartIfEnabled at Agent login.
	starter, ok := adapter.(interface{ StartIfEnabled(context.Context) error })
	if !ok {
		t.Fatal("native adapter does not implement StartIfEnabled")
	}
	if err := adapter.SetAutostart(ctx, false); err != nil {
		t.Fatal(err)
	}
	if enabled, err := adapter.Autostart(ctx); err != nil || enabled {
		t.Fatalf("Autostart disabled = %v, %v", enabled, err)
	}
	if err := starter.StartIfEnabled(ctx); err != nil {
		t.Fatalf("StartIfEnabled disabled: %v", err)
	}
	if active, _ := adapter.Active(ctx); active {
		t.Fatal("StartIfEnabled started despite disabled autostart")
	}
	if err := adapter.SetAutostart(ctx, true); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "flashserver", "autostart")
	if blob, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(blob)) != "enabled" {
		t.Fatalf("autostart marker = %q, %v", blob, err)
	}
	if err := starter.StartIfEnabled(ctx); err != nil {
		t.Fatalf("StartIfEnabled enabled: %v", err)
	}
	if active, _ := adapter.Active(ctx); !active {
		t.Fatal("StartIfEnabled did not start the daemon")
	}
	if err := adapter.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestNativeAdapterRequiresStateDir(t *testing.T) {
	if _, err := NewNativeAdapter(NativeAdapterOptions{}); err == nil {
		t.Fatal("NewNativeAdapter without state dir succeeded")
	}
}
