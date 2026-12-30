package runtimecontrol

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// ErrRebootRequired reports that the platform setup asked for a restart before
// the runtime can be used (Windows WSL2 enablement). The control plane exposes
// it as state reboot_required instead of a generic failed.
var ErrRebootRequired = errors.New("restart required to finish the runtime install")

// SetupOperator implements Operator by running the installed flashserver-setup
// binary. The Agent never reimplements installation; it only orchestrates the
// setup process and translates its progress output into Agent events.
type SetupOperator struct {
	// SetupPath is the flashserver-setup executable.
	SetupPath string
	// PrefixArgs are inserted before the subcommand (tests use this to invoke a
	// helper process; production leaves it empty).
	PrefixArgs []string
	// BaseArgs are appended after the subcommand, for example
	// --backend native --bin-dir ... --prefix ... --agent.
	BaseArgs []string
	// Log receives raw setup output for diagnostics (optional).
	Log io.Writer
}

func (o *SetupOperator) Install(ctx context.Context, report Reporter) error {
	return o.run(ctx, append([]string{"install"}, o.BaseArgs...), report)
}

// PreviewRefreshDeviceID runs the read-only refresh preview in flashserver-setup
// and returns whether the derived identity differs from the stored one.
func (o *SetupOperator) PreviewRefreshDeviceID(ctx context.Context) (bool, error) {
	changed, found, err := o.runRefresh(ctx, append([]string{"refresh-device-id", "--preview"}, o.BaseArgs...), nil)
	if err != nil {
		return false, err
	}
	if !found {
		return false, fmt.Errorf("%w: setup did not report the refresh preview result", errRefreshUnsupported)
	}
	return changed, nil
}

// RefreshDeviceID delegates the explicit identity refresh to flashserver-setup.
// BaseArgs carries --agent-managed so setup writes the store/unit without
// restarting the runtime; the Agent restarts the adapter only when setup
// reports that the derived identity changed.
func (o *SetupOperator) RefreshDeviceID(ctx context.Context, report Reporter) (bool, error) {
	changed, found, err := o.runRefresh(ctx, append([]string{"refresh-device-id", "--yes"}, o.BaseArgs...), report)
	if err != nil {
		return false, err
	}
	if !found {
		return false, fmt.Errorf("%w: setup did not report the refresh result", errRefreshUnsupported)
	}
	return changed, nil
}

func (o *SetupOperator) runRefresh(ctx context.Context, args []string, report Reporter) (bool, bool, error) {
	changed := false
	found := false
	err := o.runCaptured(ctx, args, report, func(line string) {
		if value, ok := parseDeviceIDRefreshResult(line); ok {
			changed = value
			found = true
		}
	})
	return changed, found, err
}

func parseDeviceIDRefreshResult(line string) (bool, bool) {
	line = strings.TrimSpace(line)
	const prefix = "DEVICE_ID_REFRESH changed="
	if !strings.HasPrefix(line, prefix) {
		return false, false
	}
	value := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	switch value {
	case "true", "1":
		return true, true
	case "false", "0":
		return false, true
	default:
		return false, false
	}
}

func (o *SetupOperator) run(ctx context.Context, args []string, report Reporter) error {
	return o.runCaptured(ctx, args, report, nil)
}

func (o *SetupOperator) runCaptured(ctx context.Context, args []string, report Reporter, capture func(string)) error {
	if strings.TrimSpace(o.SetupPath) == "" {
		return errInstallUnsupported
	}
	if report != nil {
		report(Progress{Phase: PhasePreparing, Percent: 0, Message: "starting flashserver-setup"})
	}
	cmd := exec.CommandContext(ctx, o.SetupPath, append(append([]string{}, o.PrefixArgs...), args...)...)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return fmt.Errorf("start flashserver-setup: %w", err)
	}
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		o.scan(pr, report, capture)
	}()
	err := cmd.Wait()
	_ = pw.Close()
	<-scanDone
	if err != nil {
		msg := err.Error()
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 3 {
			err = ErrRebootRequired
			msg = "restart Windows, then retry"
		}
		if report != nil {
			report(Progress{Phase: PhaseFailed, Percent: 0, Message: msg})
		}
		return fmt.Errorf("flashserver-setup %s: %w", args[0], err)
	}
	if report != nil {
		report(Progress{Phase: PhaseDone, Percent: 100, Message: "complete"})
	}
	return nil
}

func (o *SetupOperator) scan(r io.Reader, report Reporter, capture func(string)) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if o.Log != nil {
			fmt.Fprintln(o.Log, line)
		}
		if capture != nil {
			capture(line)
		}
		p, ok := ParseSetupProgress(line)
		if ok && report != nil {
			report(p)
		}
	}
}

// ParseSetupProgress recognizes the machine-readable progress lines emitted by
// flashserver-setup. The primary form is:
//
//	PHASE <name> <percent> [message]
//
// The human-friendly "[2/8] Installing ... ok" lines are also mapped so an
// older setup binary still produces useful progress.
func ParseSetupProgress(line string) (Progress, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return Progress{}, false
	}
	if strings.HasPrefix(line, "PHASE ") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return Progress{}, false
		}
		percent, err := strconv.Atoi(fields[2])
		if err != nil {
			return Progress{}, false
		}
		msg := ""
		if len(fields) > 3 {
			msg = strings.Join(fields[3:], " ")
		}
		return Progress{Phase: normalizePhase(fields[1]), Percent: percent, Message: msg}, true
	}
	if strings.HasPrefix(line, "DONE ") {
		return Progress{Phase: PhaseDone, Percent: 100}, true
	}
	if strings.HasPrefix(line, "[") {
		if end := strings.Index(line, "]"); end > 1 {
			step := line[1:end]
			parts := strings.SplitN(step, "/", 2)
			if len(parts) == 2 {
				n, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
				total, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
				if e1 == nil && e2 == nil && total > 0 {
					percent := n * 100 / total
					return Progress{Phase: phaseForStep(line), Percent: percent, Message: strings.TrimSpace(line[end+1:])}, true
				}
			}
		}
	}
	if strings.HasPrefix(line, "download ") {
		return Progress{Phase: PhaseDownload, Percent: 20, Message: strings.TrimSpace(strings.TrimPrefix(line, "download "))}, true
	}
	return Progress{}, false
}

func normalizePhase(phase string) string {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case PhasePreparing, PhaseDownload, PhaseVerify, PhaseInstall, PhaseStart, PhaseHealth, PhaseDone, PhaseFailed, PhaseRepair, PhaseNegotiate, PhaseCompatible:
		return strings.ToLower(strings.TrimSpace(phase))
	default:
		return strings.ToLower(strings.TrimSpace(phase))
	}
}

func phaseForStep(line string) string {
	l := strings.ToLower(line)
	switch {
	case strings.Contains(l, "download"):
		return PhaseDownload
	case strings.Contains(l, "health"):
		return PhaseHealth
	case strings.Contains(l, "start"), strings.Contains(l, "checking wsl2"):
		return PhaseStart
	case strings.Contains(l, "install"), strings.Contains(l, "config"), strings.Contains(l, "prepar"):
		return PhaseInstall
	default:
		return PhaseInstall
	}
}
