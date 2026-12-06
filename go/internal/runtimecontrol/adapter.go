package runtimecontrol

import "context"

// Adapter abstracts the OS service manager. Linux uses systemd; Windows uses
// WSL + the systemd unit inside the shared distro.
type Adapter interface {
	Installed(ctx context.Context) (bool, error)
	Active(ctx context.Context) (bool, error)
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
	Logs(ctx context.Context, tail int) (string, error)
}
