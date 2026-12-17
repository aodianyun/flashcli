//go:build windows

package nativeexec

import "errors"

// Windows native-exec support is deliberately deferred. Keep the Python-infer
// CLI buildable on Windows and fail closed when a native-exec bundle is chosen.
var errNativeExecUnsupported = errors.New("native-exec is not supported on Windows in this version; use a Python bundle")

func platformSupported() error { return errNativeExecUnsupported }
