//go:build windows

package nativeabi

import "errors"

// Windows native-abi support is deliberately deferred. Keep the package
// buildable so the Python-infer CLI can ship on Windows, and fail closed when a
// native-abi bundle is selected.
var errNativeUnsupported = errors.New("native-abi is not supported on Windows in this version; use a Python bundle")

func openLibrary(string, bool) (uintptr, error) {
	return 0, errNativeUnsupported
}

func closeLibrary(uintptr) error {
	return nil
}
