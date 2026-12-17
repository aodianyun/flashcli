//go:build !windows

package nativeabi

import "github.com/ebitengine/purego"

func openLibrary(path string, global bool) (uintptr, error) {
	mode := purego.RTLD_NOW
	if global {
		mode |= purego.RTLD_GLOBAL
	}
	return purego.Dlopen(path, mode)
}

func closeLibrary(handle uintptr) error {
	return purego.Dlclose(handle)
}
