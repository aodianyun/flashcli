//go:build linux

package setup

import (
	"context"
	"testing"
)

func TestDetect(t *testing.T) {
	env := Detect(context.Background())
	if env.OS != "linux" {
		t.Fatalf("env.OS = %q, want linux", env.OS)
	}
	if env.Arch == "" {
		t.Fatalf("env = %+v", env)
	}
	if env.WSL {
		t.Fatal("WSL should not be reported on a native Linux host")
	}
}
