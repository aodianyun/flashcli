//go:build !windows

package runtimecontrol

import "errors"

// NewNativeAdapter is only implemented by the Windows native backend.
func NewNativeAdapter(NativeAdapterOptions) (Adapter, error) {
	return nil, errors.New("native Windows runtime adapter is only available on Windows")
}
