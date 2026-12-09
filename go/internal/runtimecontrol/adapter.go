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
