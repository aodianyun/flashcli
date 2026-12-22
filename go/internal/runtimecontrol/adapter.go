package runtimecontrol

import (
	"context"
	"strings"
)

// Adapter abstracts the OS service manager. Linux uses systemd; Windows uses
// WSL + the systemd unit inside the shared distro.
type Adapter interface {
	Installed(ctx context.Context) (bool, error)
	Active(ctx context.Context) (bool, error)
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
	// StartIfEnabled is called by the Agent after it has loaded its control
	// file. It starts the runtime only when the runtime's own autostart
	// preference or a pending one-shot start request asks for it. The native
	// adapter owns that policy; service-manager backed adapters leave boot
	// start to the service manager and treat it as a no-op.
	StartIfEnabled(ctx context.Context) error
	// Autostart reports whether the service is enabled at boot. It returns
	// errAutostartUnsupported when the platform has no separate enable state.
	Autostart(ctx context.Context) (bool, error)
	// SetAutostart enables or disables boot auto-start without starting or
	// stopping a running service.
	SetAutostart(ctx context.Context, enabled bool) error
	// CloseHost optionally shuts down the host that backs the runtime. On
	// Windows this terminates the WSL distribution; Linux uses the host itself
	// and treats it as a no-op. The Agent calls it only after the service is
	// confirmed stopped, because probing a stopped WSL unit would start the
	// distro again.
	CloseHost(ctx context.Context) error
	Logs(ctx context.Context, tail int) (string, error)
}

// parseEnabledState interprets `systemctl is-enabled` output. known is false
// when the output is not a state this code understands.
func parseEnabledState(out []byte) (enabled, known bool) {
	switch strings.TrimSpace(string(out)) {
	case "enabled", "enabled-runtime":
		return true, true
	case "disabled", "masked", "masked-runtime", "static", "indirect",
		"generated", "transient", "alias", "linked", "linked-runtime", "not-found":
		return false, true
	}
	return false, false
}

// resolveWSLExecutable picks the wsl.exe path from explicit host facts.
// systemRootPath maps a non-empty SystemRoot to System32\wsl.exe and exists
// reports whether that candidate is present on disk. A missing candidate
// falls back to PATH lookup.
func resolveWSLExecutable(systemRoot string, systemRootPath func(string) string, exists func(string) bool) string {
	if systemRoot != "" {
		p := systemRootPath(systemRoot)
		if exists(p) {
			return p
		}
	}
	return "wsl.exe"
}

// wslGuestArgs builds the command line passed to wsl.exe for a command inside
// the service distribution. The executable name must be the first argument
// after "--"; dropping it makes WSL pass the command's first flag to the
// default shell (for example "is-active: command not found").
func wslGuestArgs(distro, name string, args ...string) []string {
	command := []string{"-d", distro, "-u", "root", "--", name}
	return append(command, args...)
}
