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
	if out, err := a.run(ctx, "systemctl", "start", a.service); err != nil {
		return fmt.Errorf("wsl systemctl start %s: %w (%s)", a.service, err, string(out))
	}
	return nil
}

func (a *wslAdapter) Stop(ctx context.Context) error {
	if out, err := a.run(ctx, "systemctl", "stop", a.service); err != nil {
		return fmt.Errorf("wsl systemctl stop %s: %w (%s)", a.service, err, string(out))
	}
	return nil
}

func (a *wslAdapter) Restart(ctx context.Context) error {
	if out, err := a.run(ctx, "systemctl", "restart", a.service); err != nil {
		return fmt.Errorf("wsl systemctl restart %s: %w (%s)", a.service, err, string(out))
	}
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
