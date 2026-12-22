//go:build windows

package nativeabi

// Windows native-abi support is deliberately deferred. Keep the package
// buildable so the Python-infer CLI can ship on Windows, and fail closed when a
// native-abi bundle is selected.
func openLibrary(string, bool) (uintptr, error) {
	return 0, libraryLoadSupportFor("windows")
}

func closeLibrary(uintptr) error {
	return nil
}
