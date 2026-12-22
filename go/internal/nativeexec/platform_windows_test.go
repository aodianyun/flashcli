//go:build windows

package nativeexec

import (
	"context"
	"errors"
	"testing"
)

func TestStartFailsClosedOnWindows(t *testing.T) {
	spec := Spec{Command: []string{"cmd.exe", "/c", "echo hi"}, Transport: "stdio"}
	ph := Placeholders{BundleRoot: t.TempDir()}
	_, err := Start(context.Background(), spec, ph, nil)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Start error = %v, want fail-closed unsupported error", err)
	}
}
