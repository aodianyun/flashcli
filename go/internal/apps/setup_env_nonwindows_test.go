//go:build !windows

package apps

import (
	"strings"
	"testing"
)

func TestSetupEnvMapsWindowsHome(t *testing.T) {
	env := setupEnv(`C:\Users\Demo`)
	found := ""
	for _, item := range env {
		if strings.HasPrefix(item, "HOME=") {
			found = strings.TrimPrefix(item, "HOME=")
		}
	}
	if found != "/mnt/c/Users/Demo" {
		t.Fatalf("HOME = %q", found)
	}
}
