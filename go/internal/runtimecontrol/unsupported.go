package runtimecontrol

import (
	"context"
	"errors"
)

// unsupportedAdapter is the fail-closed adapter contract used on platforms
// without a flashserver service backend.
type unsupportedAdapter struct{}

var errUnsupported = errors.New("runtime service control is supported on Linux and Windows only")

func (unsupportedAdapter) Installed(context.Context) (bool, error) { return false, nil }
func (unsupportedAdapter) Active(context.Context) (bool, error)    { return false, nil }
func (unsupportedAdapter) Start(context.Context) error             { return errUnsupported }
func (unsupportedAdapter) Stop(context.Context) error              { return errUnsupported }
func (unsupportedAdapter) Restart(context.Context) error           { return errUnsupported }
func (unsupportedAdapter) StartIfEnabled(context.Context) error    { return errUnsupported }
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
