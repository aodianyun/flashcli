//go:build !linux && !windows

package runtimecontrol

// NewAdapter returns an adapter that reports unsupported service control on
// platforms without a flashserver backend.
func NewAdapter(_, _ string) Adapter { return unsupportedAdapter{} }
