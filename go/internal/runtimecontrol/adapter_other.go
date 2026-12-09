//go:build !linux && !windows

package runtimecontrol

import (
	"context"
	"errors"
)

type unsupportedAdapter struct{}

// NewAdapter returns an adapter that reports unsupported service control on
// platforms without a flashserver backend.
func NewAdapter(_, _ string) Adapter { return unsupportedAdapter{} }

var errUnsupported = errors.New("runtime service control is supported on Linux and Windows only")

func (unsupportedAdapter) Installed(context.Context) (bool, error) { return false, nil }
func (unsupportedAdapter) Active(context.Context) (bool, error)    { return false, nil }
func (unsupportedAdapter) Start(context.Context) error             { return errUnsupported }
func (unsupportedAdapter) Stop(context.Context) error              { return errUnsupported }
func (unsupportedAdapter) Restart(context.Context) error           { return errUnsupported }
func (unsupportedAdapter) Autostart(context.Context) (bool, error) {
	return false, errAutostartUnsupported
}
func (unsupportedAdapter) SetAutostart(context.Context, bool) error {
	return errAutostartUnsupported
}
func (unsupportedAdapter) CloseHost(context.Context) error { return nil }
func (unsupportedAdapter) Logs(context.Context, int) (string, error) {
	return "", errUnsupported
}
