//go:build windows

package nativeabi

import (
	"strings"
	"testing"
)

func TestOpenLibraryFailsClosedOnWindows(t *testing.T) {
	if _, err := openLibrary("demo.dll", true); err == nil || !strings.Contains(err.Error(), "not supported on Windows") {
		t.Fatalf("openLibrary error = %v, want fail-closed unsupported error", err)
	}
}
