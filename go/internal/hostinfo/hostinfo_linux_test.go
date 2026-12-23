//go:build linux

package hostinfo

import (
	"strings"
	"testing"
)

func TestHostInfoLinuxFacts(t *testing.T) {
	release := KernelRelease()
	if strings.TrimSpace(release) == "" {
		t.Fatal("Linux kernel release is empty")
	}
	if strings.TrimSpace(release) != release || strings.ContainsAny(release, "\r\n") {
		t.Fatalf("Linux kernel release is not trimmed: %q", release)
	}
	t.Setenv("WSL_DISTRO_NAME", "Ubuntu")
	if !IsWSL() {
		t.Fatal("WSL_DISTRO_NAME should select the WSL contract")
	}
}
