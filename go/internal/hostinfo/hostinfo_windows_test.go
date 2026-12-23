//go:build windows

package hostinfo

import "testing"

func TestHostInfoWindowsFacts(t *testing.T) {
	if release := KernelRelease(); release != "" {
		t.Fatalf("native Windows kernel release = %q, want empty", release)
	}
	t.Setenv("WSL_DISTRO_NAME", "Ubuntu")
	if IsWSL() {
		t.Fatal("native Windows must never report WSL")
	}
}
