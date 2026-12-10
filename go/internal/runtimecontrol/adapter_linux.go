//go:build linux

package runtimecontrol

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// autostartMarkerPath mirrors the file read by flashserver's /api/v1/system.
// It is a variable so tests can redirect it away from /etc.
var autostartMarkerPath = "/etc/flashserver/autostart"

type systemdAdapter struct {
	service string
}

// NewAdapter returns the native Linux systemd adapter.
func NewAdapter(service, _ string) Adapter {
	return &systemdAdapter{service: service}
}

func (a *systemdAdapter) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, err
	}
	return out, nil
}

func (a *systemdAdapter) Installed(ctx context.Context) (bool, error) {
	out, err := a.run(ctx, "systemctl", "cat", a.service)
	if err == nil {
		return true, nil
	}
	if _, ok := err.(*exec.ExitError); ok {
		// `systemctl cat` is non-zero for a missing unit, but also when systemd
		// is not running or the bus is unavailable. Only the former means the
		// service is absent; the rest must surface instead of triggering a
		// reinstall.
		text := strings.ToLower(string(out))
		if strings.Contains(text, "no files found") || strings.Contains(text, "could not be found") || strings.Contains(text, "not found") {
			return false, nil
		}
		return false, fmt.Errorf("systemctl cat %s: %w (%s)", a.service, err, string(out))
	}
	return false, fmt.Errorf("systemctl cat %s: %w (%s)", a.service, err, string(out))
}

func (a *systemdAdapter) Active(ctx context.Context) (bool, error) {
	out, err := a.run(ctx, "systemctl", "is-active", "--quiet", a.service)
	if err == nil {
		return true, nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		switch exitErr.ExitCode() {
		case 3, 4:
			return false, nil
		}
		return false, fmt.Errorf("systemctl is-active %s: %w (%s)", a.service, err, string(out))
	}
	return false, fmt.Errorf("systemctl is-active %s: %w", a.service, err)
}

func (a *systemdAdapter) Start(ctx context.Context) error {
	// Clear a start-limit failure: a unit that hit StartLimitBurst is refused
	// otherwise, so an operator (or the desktop) could not start it again.
	_, _ = a.run(ctx, "systemctl", "reset-failed", a.service)
	if out, err := a.run(ctx, "systemctl", "start", a.service); err != nil {
		return fmt.Errorf("systemctl start %s: %w (%s)", a.service, err, string(out))
	}
	return nil
}

func (a *systemdAdapter) Stop(ctx context.Context) error {
	if out, err := a.run(ctx, "systemctl", "stop", a.service); err != nil {
		return fmt.Errorf("systemctl stop %s: %w (%s)", a.service, err, string(out))
	}
	return nil
}

func (a *systemdAdapter) Restart(ctx context.Context) error {
	// Same reason as Start: restart is refused while the unit is rate limited.
	_, _ = a.run(ctx, "systemctl", "reset-failed", a.service)
	if out, err := a.run(ctx, "systemctl", "restart", a.service); err != nil {
		return fmt.Errorf("systemctl restart %s: %w (%s)", a.service, err, string(out))
	}
	return nil
}

func (a *systemdAdapter) Autostart(ctx context.Context) (bool, error) {
	out, err := a.run(ctx, "systemctl", "is-enabled", a.service)
	if enabled, known := parseEnabledState(out); known {
		return enabled, nil
	}
	if err != nil {
		return false, fmt.Errorf("systemctl is-enabled %s: %w (%s)", a.service, err, string(out))
	}
	return false, fmt.Errorf("systemctl is-enabled %s: unexpected output %q", a.service, strings.TrimSpace(string(out)))
}

func (a *systemdAdapter) SetAutostart(ctx context.Context, enabled bool) error {
	action := "disable"
	marker := "disabled\n"
	if enabled {
		action = "enable"
		marker = "enabled\n"
	}
	if out, err := a.run(ctx, "systemctl", action, a.service); err != nil {
		return fmt.Errorf("systemctl %s %s: %w (%s)", action, a.service, err, string(out))
	}
	// The marker only feeds /api/v1/system; a failure here must not undo a
	// successful systemd change.
	if err := os.MkdirAll(filepath.Dir(autostartMarkerPath), 0o755); err == nil {
		_ = os.WriteFile(autostartMarkerPath, []byte(marker), 0o644)
	}
	return nil
}

// CloseHost is a no-op on native Linux: the service host is the machine.
func (a *systemdAdapter) CloseHost(context.Context) error { return nil }

func (a *systemdAdapter) Logs(ctx context.Context, tail int) (string, error) {
	if tail <= 0 {
		tail = 200
	}
	out, err := a.run(ctx, "journalctl", "-u", a.service, "-n", strconv.Itoa(tail), "--no-pager")
	if err != nil {
		return string(out), fmt.Errorf("journalctl -u %s: %w", a.service, err)
	}
	return string(out), nil
}
