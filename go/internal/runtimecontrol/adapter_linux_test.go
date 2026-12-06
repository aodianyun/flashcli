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
		"systemctl start flashserver",
		"systemctl stop flashserver",
		"systemctl restart flashserver",
		"journalctl -u flashserver -n 7 --no-pager",
	} {
		if !strings.Contains(string(blob), want) {
			t.Fatalf("calls missing %q:\n%s", want, blob)
		}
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
