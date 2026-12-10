//go:build linux

package runtimecontrol

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeSystemdTools(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	systemctl := `#!/bin/sh
printf 'systemctl %s\n' "$*" >> "$CALL_LOG"
case "$1" in
  cat) if [ "${CAT_EXIT:-0}" != "0" ]; then echo "${CAT_OUT:-No files found for flashserver.service.}"; fi; exit "${CAT_EXIT:-0}" ;;
  is-active) exit "${ACTIVE_EXIT:-0}" ;;
  is-enabled) echo "${ENABLED_OUT:-enabled}"; exit "${ENABLED_EXIT:-0}" ;;
  *) exit "${ACTION_EXIT:-0}" ;;
esac
`
	journalctl := `#!/bin/sh
printf 'journalctl %s\n' "$*" >> "$CALL_LOG"
echo "line1"
echo "line2"
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(systemctl), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "journalctl"), []byte(journalctl), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CALL_LOG", log)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	oldMarker := autostartMarkerPath
	autostartMarkerPath = filepath.Join(dir, "autostart")
	t.Cleanup(func() { autostartMarkerPath = oldMarker })
	return log
}

func TestSystemdAdapterLifecycle(t *testing.T) {
	log := fakeSystemdTools(t)
	a := NewAdapter("flashserver", "")

	installed, err := a.Installed(context.Background())
	if err != nil || !installed {
		t.Fatalf("Installed = %v, %v", installed, err)
	}
	active, err := a.Active(context.Background())
	if err != nil || !active {
		t.Fatalf("Active = %v, %v", active, err)
	}
	for _, call := range []func(context.Context) error{a.Start, a.Stop, a.Restart} {
		if err := call(context.Background()); err != nil {
			t.Fatalf("lifecycle: %v", err)
		}
	}
	enabled, err := a.Autostart(context.Background())
	if err != nil || !enabled {
		t.Fatalf("Autostart = %v, %v", enabled, err)
	}
	if err := a.SetAutostart(context.Background(), false); err != nil {
		t.Fatalf("disable autostart: %v", err)
	}
	if err := a.SetAutostart(context.Background(), true); err != nil {
		t.Fatalf("enable autostart: %v", err)
	}
	marker, err := os.ReadFile(autostartMarkerPath)
	if err != nil || strings.TrimSpace(string(marker)) != "enabled" {
		t.Fatalf("marker = %q, %v", marker, err)
	}
	logs, err := a.Logs(context.Background(), 7)
	if err != nil || !strings.Contains(logs, "line1") {
		t.Fatalf("Logs = %q, %v", logs, err)
	}
	blob, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"systemctl cat flashserver",
		"systemctl is-active --quiet flashserver",
		"systemctl reset-failed flashserver",
		"systemctl start flashserver",
		"systemctl stop flashserver",
		"systemctl restart flashserver",
		"systemctl is-enabled flashserver",
		"systemctl disable flashserver",
		"systemctl enable flashserver",
		"journalctl -u flashserver -n 7 --no-pager",
	} {
		if !strings.Contains(string(blob), want) {
			t.Fatalf("calls missing %q:\n%s", want, blob)
		}
	}
}

func TestSystemdAdapterAutostartStates(t *testing.T) {
	fakeSystemdTools(t)
	a := NewAdapter("flashserver", "")

	t.Setenv("ENABLED_OUT", "disabled")
	t.Setenv("ENABLED_EXIT", "1")
	if enabled, err := a.Autostart(context.Background()); err != nil || enabled {
		t.Fatalf("disabled = %v, %v", enabled, err)
	}
	t.Setenv("ENABLED_OUT", "static")
	if enabled, err := a.Autostart(context.Background()); err != nil || enabled {
		t.Fatalf("static = %v, %v", enabled, err)
	}
	t.Setenv("ENABLED_OUT", "weird-state")
	t.Setenv("ENABLED_EXIT", "0")
	if _, err := a.Autostart(context.Background()); err == nil {
		t.Fatal("expected an error for unknown is-enabled output")
	}
}

func TestSystemdAdapterInactiveAndMissing(t *testing.T) {
	fakeSystemdTools(t)
	a := NewAdapter("flashserver", "")

	t.Setenv("ACTIVE_EXIT", "3")
	if active, err := a.Active(context.Background()); err != nil || active {
		t.Fatalf("inactive = %v, %v", active, err)
	}
	t.Setenv("ACTIVE_EXIT", "4")
	if active, err := a.Active(context.Background()); err != nil || active {
		t.Fatalf("missing = %v, %v", active, err)
	}
	t.Setenv("ACTIVE_EXIT", "1")
	if _, err := a.Active(context.Background()); err == nil {
		t.Fatal("expected a systemctl error for exit 1")
	}

	t.Setenv("CAT_EXIT", "1")
	if installed, err := a.Installed(context.Background()); err != nil || installed {
		t.Fatalf("not installed = %v, %v", installed, err)
	}

	t.Setenv("CAT_EXIT", "2")
	t.Setenv("CAT_OUT", "System has not been booted with systemd as init system (PID 1). Can't operate.")
	if _, err := a.Installed(context.Background()); err == nil {
		t.Fatal("expected a systemd/bus error instead of 'not installed'")
	}
}

func TestSystemdAdapterMissingBinaryWrapsError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	a := &systemdAdapter{service: "flashserver"}
	if _, err := a.Installed(context.Background()); err == nil {
		t.Fatal("expected an error when systemctl is absent")
	}
}

func TestSystemdAdapterActionFailure(t *testing.T) {
	fakeSystemdTools(t)
	t.Setenv("ACTION_EXIT", "5")
	a := NewAdapter("flashserver", "")
	for name, call := range map[string]func(context.Context) error{
		"start": a.Start, "stop": a.Stop, "restart": a.Restart,
	} {
		if err := call(context.Background()); err == nil || !strings.Contains(err.Error(), "systemctl") {
			t.Fatalf("%s error = %v", name, err)
		}
	}
}
