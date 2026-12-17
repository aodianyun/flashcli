//go:build windows

package nativeexec

import (
	"context"
	"strings"
	"testing"
)

func TestStartFailsClosedOnWindows(t *testing.T) {
	spec := Spec{Command: []string{"cmd.exe", "/c", "echo hi"}, Transport: "stdio"}
	ph := Placeholders{BundleRoot: t.TempDir()}
	_, err := Start(context.Background(), spec, ph, nil)
	if err == nil || !strings.Contains(err.Error(), "not supported on Windows") {
		t.Fatalf("Start error = %v, want fail-closed unsupported error", err)
	}
}
