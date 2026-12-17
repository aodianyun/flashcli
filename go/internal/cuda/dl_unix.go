//go:build !windows

package cuda

import "github.com/ebitengine/purego"

func loadable(path string) bool {
	handle, err := purego.Dlopen(path, purego.RTLD_NOW)
	if err != nil {
		return false
	}
	_ = purego.Dlclose(handle)
	return true
}

func loadableBare(soname string) bool {
	handle, err := purego.Dlopen(soname, purego.RTLD_NOW)
	if err != nil {
		return false
	}
	_ = purego.Dlclose(handle)
	return true
}
