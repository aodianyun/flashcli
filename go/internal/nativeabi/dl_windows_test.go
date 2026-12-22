//go:build windows

package nativeabi

import (
	"errors"
	"testing"
)

func TestOpenLibraryFailsClosedOnWindows(t *testing.T) {
	if _, err := openLibrary("demo.dll", true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("openLibrary error = %v, want fail-closed unsupported error", err)
	}
}
