package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/autostart"
)

// commandOutcome is the normalized result of one adapter command invocation.
// Keeping the exit status as an explicit value lets the service policy be
// exercised with fakes on every OS.
type commandOutcome struct {
	Output   []byte
	Err      error
	ExitCode int
	Exited   bool
}

type commandRunner func(ctx context.Context, name string, args ...string) commandOutcome

// execCommandRunner runs a host or guest command through os/exec and
// normalizes its exit status into a commandOutcome.
func execCommandRunner(ctx context.Context, name string, args ...string) commandOutcome {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	result := commandOutcome{Output: out, Err: err}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			result.Exited = true
			result.ExitCode = exitErr.ExitCode()
		}
	}
	return result
}

type serviceFlavor int

const (
	// serviceFlavorSystemd is the native Linux service manager.
	serviceFlavorSystemd serviceFlavor = iota
	// serviceFlavorWSL is a systemd unit inside a WSL distribution, driven
	// through wsl.exe from the Windows host.
	serviceFlavorWSL
)

// wslAutostartTask is the ONLOGON task that starts the WSL distro at login.
// flashserver-setup creates it; the Agent toggles it together with the
// systemd unit so auto-start has one meaning on Windows.
const wslAutostartTask = "flashserver-wsl"

// systemdCore is the shared service-manager policy for the native Linux
// systemd adapter and the Windows WSL adapter. All OS mechanics are injected
// through run/runHost/hostExec and the marker path.
type systemdCore struct {
	service    string
	flavor     serviceFlavor
	distro     string
	markerPath string
	run        commandRunner
	runHost    commandRunner
	hostExec   func() string
}

func newSystemdCore(service string, flavor serviceFlavor, run commandRunner) *systemdCore {
	return &systemdCore{service: service, flavor: flavor, run: run}
}

func (a *systemdCore) label() string {
	if a.flavor == serviceFlavorWSL {
		return "wsl "
	}
	return ""
}

func (a *systemdCore) Installed(ctx context.Context) (bool, error) {
	out := a.run(ctx, "systemctl", "cat", a.service)
	if out.Err == nil {
		return true, nil
	}
	if out.Exited {
		// `systemctl cat` is non-zero for a missing unit, but also when systemd
		// is not running or the bus is unavailable. Only the former means the
		// service is absent; the rest must surface instead of triggering a
		// reinstall. The WSL adapter has always treated any exit error as
		// absent because wsl.exe reports its own relay failures separately.
		if a.flavor == serviceFlavorWSL {
			return false, nil
		}
		text := strings.ToLower(string(out.Output))
		if strings.Contains(text, "no files found") || strings.Contains(text, "could not be found") || strings.Contains(text, "not found") {
			return false, nil
		}
	}
	return false, fmt.Errorf("%ssystemctl cat %s: %w (%s)", a.label(), a.service, out.Err, string(out.Output))
}

func (a *systemdCore) Active(ctx context.Context) (bool, error) {
	out := a.run(ctx, "systemctl", "is-active", "--quiet", a.service)
	if out.Err == nil {
		return true, nil
	}
	if out.Exited {
		switch out.ExitCode {
		case 3, 4:
			return false, nil
		}
		return false, fmt.Errorf("%ssystemctl is-active %s: %w (%s)", a.label(), a.service, out.Err, string(out.Output))
	}
	return false, fmt.Errorf("%ssystemctl is-active %s: %w", a.label(), a.service, out.Err)
}

func (a *systemdCore) Start(ctx context.Context) error {
	// Clear a start-limit failure: a unit that hit StartLimitBurst is refused
	// otherwise, so an operator (or the desktop) could not start it again.
	_ = a.run(ctx, "systemctl", "reset-failed", a.service)
	if out := a.run(ctx, "systemctl", "start", a.service); out.Err != nil {
		return fmt.Errorf("%ssystemctl start %s: %w (%s)", a.label(), a.service, out.Err, string(out.Output))
	}
	return nil
}

func (a *systemdCore) Stop(ctx context.Context) error {
	if out := a.run(ctx, "systemctl", "stop", a.service); out.Err != nil {
		return fmt.Errorf("%ssystemctl stop %s: %w (%s)", a.label(), a.service, out.Err, string(out.Output))
	}
	if a.flavor == serviceFlavorWSL {
		// End the keepalive session so a stopped service does not keep the
		// distro alive forever. pkill exits non-zero when no keepalive is
		// running.
		_ = a.run(ctx, "pkill", "-f", "sleep infinity")
	}
	return nil
}

func (a *systemdCore) Restart(ctx context.Context) error {
	// Same reason as Start: restart is refused while the unit is rate limited.
	_ = a.run(ctx, "systemctl", "reset-failed", a.service)
	if out := a.run(ctx, "systemctl", "restart", a.service); out.Err != nil {
		return fmt.Errorf("%ssystemctl restart %s: %w (%s)", a.label(), a.service, out.Err, string(out.Output))
	}
	return nil
}

func (a *systemdCore) Autostart(ctx context.Context) (bool, error) {
	out := a.run(ctx, "systemctl", "is-enabled", a.service)
	if enabled, known := parseEnabledState(out.Output); known {
		return enabled, nil
	}
	if out.Err != nil {
		return false, fmt.Errorf("%ssystemctl is-enabled %s: %w (%s)", a.label(), a.service, out.Err, string(out.Output))
	}
	display := string(out.Output)
	if a.flavor == serviceFlavorSystemd {
		display = strings.TrimSpace(display)
	}
	return false, fmt.Errorf("%ssystemctl is-enabled %s: unexpected output %q", a.label(), a.service, display)
}

func (a *systemdCore) SetAutostart(ctx context.Context, enabled bool) error {
	action := "disable"
	marker := "disabled\n"
	taskFlag := "/DISABLE"
	if enabled {
		action = "enable"
		marker = "enabled\n"
		taskFlag = "/ENABLE"
	}
	if out := a.run(ctx, "systemctl", action, a.service); out.Err != nil {
		return fmt.Errorf("%ssystemctl %s %s: %w (%s)", a.label(), action, a.service, out.Err, string(out.Output))
	}
	if a.flavor == serviceFlavorWSL {
		if out := a.runHost(ctx, "schtasks.exe", "/Change", "/TN", wslAutostartTask, taskFlag); out.Err != nil {
			return fmt.Errorf("schtasks %s %s: %w (%s)", taskFlag, wslAutostartTask, out.Err, string(out.Output))
		}
		// The marker only feeds /api/v1/system; a failure here must not undo a
		// successful systemd change.
		_ = a.run(ctx, "sh", "-c", "mkdir -p "+path.Dir(autostart.LinuxMarkerPath)+
			" && printf '%s\\n' "+strings.TrimSuffix(marker, "\n")+" > "+autostart.LinuxMarkerPath)
		return nil
	}
	// The marker only feeds /api/v1/system; a failure here must not undo a
	// successful systemd change.
	if err := os.MkdirAll(filepath.Dir(a.markerPath), 0o755); err == nil {
		_ = os.WriteFile(a.markerPath, []byte(marker), 0o644)
	}
	return nil
}

// CloseHost is a no-op on native Linux: the service host is the machine. On
// Windows it terminates the WSL distribution, and must be called only after
// the service is confirmed stopped because any systemctl probe would start
// the distro again.
func (a *systemdCore) CloseHost(ctx context.Context) error {
	if a.flavor != serviceFlavorWSL {
		return nil
	}
	out := a.runHost(ctx, a.hostExec(), "--terminate", a.distro)
	if out.Err != nil {
		return fmt.Errorf("wsl --terminate %s: %w (%s)", a.distro, out.Err, string(out.Output))
	}
	return nil
}

func (a *systemdCore) Logs(ctx context.Context, tail int) (string, error) {
	if tail <= 0 {
		tail = 200
	}
	out := a.run(ctx, "journalctl", "-u", a.service, "-n", strconv.Itoa(tail), "--no-pager")
	if out.Err != nil {
		return string(out.Output), fmt.Errorf("%sjournalctl -u %s: %w", a.label(), a.service, out.Err)
	}
	return string(out.Output), nil
}

// StartIfEnabled is a no-op for service-manager backed adapters: the service
// manager owns boot start, so the Agent does not start the unit itself.
func (a *systemdCore) StartIfEnabled(context.Context) error { return nil }
