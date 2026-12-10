//go:build windows

package runtimecontrol

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

// autostartTask is the ONLOGON task that starts the WSL distro at login. It is
// created by flashserver-setup; the Agent toggles it together with the systemd
// unit so auto-start has one meaning on Windows.
const autostartTask = "flashserver-wsl"

type wslAdapter struct {
	service string
	distro  string
}

// NewAdapter returns the Windows adapter that controls the systemd unit inside
// the shared WSL distribution.
func NewAdapter(service, distro string) Adapter {
	if distro == "" {
		distro = "flashserver_ubuntu"
	}
	return &wslAdapter{service: service, distro: distro}
}

func (a *wslAdapter) run(ctx context.Context, args ...string) ([]byte, error) {
	base := []string{"-d", a.distro, "-u", "root", "--"}
	cmd := exec.CommandContext(ctx, wslExe(), append(base, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, err
	}
	return out, nil
}

// wslExe returns the absolute path to wsl.exe. Go refuses executables found
// through a relative PATH entry (ErrDot), and a scheduled task/PowerShell
// wrapper can have a different PATH than the installer.
func wslExe() string {
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", "wsl.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "wsl.exe"
}

func (a *wslAdapter) Installed(ctx context.Context) (bool, error) {
	out, err := a.run(ctx, "systemctl", "cat", a.service)
	if err == nil {
		return true, nil
	}
	if _, ok := err.(*exec.ExitError); ok {
		return false, nil
	}
	return false, fmt.Errorf("wsl systemctl cat %s: %w (%s)", a.service, err, string(out))
}

func (a *wslAdapter) Active(ctx context.Context) (bool, error) {
	out, err := a.run(ctx, "systemctl", "is-active", "--quiet", a.service)
	if err == nil {
		return true, nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		switch exitErr.ExitCode() {
		case 3, 4:
			return false, nil
		}
		return false, fmt.Errorf("wsl systemctl is-active %s: %w (%s)", a.service, err, string(out))
	}
	return false, fmt.Errorf("wsl systemctl is-active %s: %w", a.service, err)
}

func (a *wslAdapter) Start(ctx context.Context) error {
	// A unit that hit StartLimitBurst refuses to start until the failure state is
	// cleared, so the desktop could never recover it without this.
	_, _ = a.run(ctx, "systemctl", "reset-failed", a.service)
	if out, err := a.run(ctx, "systemctl", "start", a.service); err != nil {
		return fmt.Errorf("wsl systemctl start %s: %w (%s)", a.service, err, string(out))
	}
	return nil
}

func (a *wslAdapter) Stop(ctx context.Context) error {
	if out, err := a.run(ctx, "systemctl", "stop", a.service); err != nil {
		return fmt.Errorf("wsl systemctl stop %s: %w (%s)", a.service, err, string(out))
	}
	// End the keepalive session so a stopped service does not keep the distro
	// alive forever. pkill exits non-zero when no keepalive is running.
	_, _ = a.run(ctx, "pkill", "-f", "sleep infinity")
	return nil
}

// CloseHost terminates the WSL distribution. It is called only after the
// service is confirmed stopped: any systemctl probe would start the distro
// again.
func (a *wslAdapter) CloseHost(ctx context.Context) error {
	out, err := a.runHost(ctx, wslExe(), "--terminate", a.distro)
	if err != nil {
		return fmt.Errorf("wsl --terminate %s: %w (%s)", a.distro, err, string(out))
	}
	return nil
}

func (a *wslAdapter) Restart(ctx context.Context) error {
	_, _ = a.run(ctx, "systemctl", "reset-failed", a.service)
	if out, err := a.run(ctx, "systemctl", "restart", a.service); err != nil {
		return fmt.Errorf("wsl systemctl restart %s: %w (%s)", a.service, err, string(out))
	}
	return nil
}

func (a *wslAdapter) runHost(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, err
	}
	return out, nil
}

func (a *wslAdapter) Autostart(ctx context.Context) (bool, error) {
	out, err := a.run(ctx, "systemctl", "is-enabled", a.service)
	if enabled, known := parseEnabledState(out); known {
		return enabled, nil
	}
	if err != nil {
		return false, fmt.Errorf("wsl systemctl is-enabled %s: %w (%s)", a.service, err, string(out))
	}
	return false, fmt.Errorf("wsl systemctl is-enabled %s: unexpected output %q", a.service, string(out))
}

func (a *wslAdapter) SetAutostart(ctx context.Context, enabled bool) error {
	action := "disable"
	taskFlag := "/DISABLE"
	marker := "disabled"
	if enabled {
		action = "enable"
		taskFlag = "/ENABLE"
		marker = "enabled"
	}
	if out, err := a.run(ctx, "systemctl", action, a.service); err != nil {
		return fmt.Errorf("wsl systemctl %s %s: %w (%s)", action, a.service, err, string(out))
	}
	if out, err := a.runHost(ctx, "schtasks.exe", "/Change", "/TN", autostartTask, taskFlag); err != nil {
		return fmt.Errorf("schtasks %s %s: %w (%s)", taskFlag, autostartTask, err, string(out))
	}
	// The marker only feeds /api/v1/system; do not fail a successful change.
	_, _ = a.run(ctx, "sh", "-c", "mkdir -p /etc/flashserver && printf '%s\\n' "+marker+" > /etc/flashserver/autostart")
	return nil
}

func (a *wslAdapter) Logs(ctx context.Context, tail int) (string, error) {
	if tail <= 0 {
		tail = 200
	}
	out, err := a.run(ctx, "journalctl", "-u", a.service, "-n", strconv.Itoa(tail), "--no-pager")
	if err != nil {
		return string(out), fmt.Errorf("wsl journalctl -u %s: %w", a.service, err)
	}
	return string(out), nil
}
