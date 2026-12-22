//go:build windows

package nativeexec

// Windows native-exec support is deliberately deferred. Keep the Python-infer
// CLI buildable on Windows and fail closed when a native-exec bundle is chosen.
func platformSupported() error { return platformSupportedFor("windows") }
