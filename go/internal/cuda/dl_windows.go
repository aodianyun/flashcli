//go:build windows

package cuda

// Native Windows CUDA DLL preparation is handled by the Python activation
// path (flashcli_bundle.cuda_userland) until the native lanes are enabled.
func loadable(string) bool     { return false }
func loadableBare(string) bool { return false }
