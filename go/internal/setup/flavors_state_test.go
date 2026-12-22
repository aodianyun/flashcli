package setup

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsInstalledFlavorMarker(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if got := readWindowsInstalledFlavor(); got != "" {
		t.Fatalf("fresh flavor marker = %q", got)
	}
	if err := writeWindowsInstalledFlavor("native"); err != nil {
		t.Fatal(err)
	}
	if got := readWindowsInstalledFlavor(); got != "native" {
		t.Fatalf("flavor marker = %q, want native", got)
	}
	if err := clearWindowsInstalledFlavor("wsl"); err != nil {
		t.Fatal(err)
	}
	if got := readWindowsInstalledFlavor(); got != "native" {
		t.Fatalf("clearing another flavor removed the marker: %q", got)
	}
	if err := clearWindowsInstalledFlavor("native"); err != nil {
		t.Fatal(err)
	}
	if got := readWindowsInstalledFlavor(); got != "" {
		t.Fatalf("flavor marker remained after uninstall: %q", got)
	}
}

func TestWindowsFlavorOnDiskDetection(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if nativeWindowsInstallOnDiskPresent() || wslWindowsInstallOnDiskPresent() {
		t.Fatal("fresh temp state must not report an installed flavor")
	}
	prefix := defaultNativeWindowsPrefix()
	if err := os.MkdirAll(prefix, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefix, "flashserver.exe"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := defaultNativeWindowsConfigPath()
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !nativeWindowsInstallOnDiskPresent() {
		t.Fatal("native install without registry/marker was not detected")
	}
	keepalive := WindowsStatePath("wsl-keepalive.vbs")
	if err := os.WriteFile(keepalive, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !wslWindowsInstallOnDiskPresent() {
		t.Fatal("WSL install marker was not detected")
	}
}

func TestSharedWSLAgentWrapperIsNotNativeInstall(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	wrapper := WindowsStatePath("agent", "flashserver-agent.vbs")
	if err := os.MkdirAll(filepath.Dir(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapper, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if nativeWindowsInstallOnDiskPresent() {
		t.Fatal("shared WSL agent wrapper was misclassified as a native install")
	}
}

func TestRunRejectsWindowsFlavorMix(t *testing.T) {
	old := readInstalledWindowsFlavors
	t.Cleanup(func() { readInstalledWindowsFlavors = old })
	for _, tc := range []struct {
		name    string
		state   windowsFlavorState
		backend string
	}{
		{"native target with WSL installed", windowsFlavorState{WSL: true}, "native"},
		{"WSL target with native installed", windowsFlavorState{Native: true}, "wsl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			readInstalledWindowsFlavors = func() (windowsFlavorState, error) { return tc.state, nil }
			err := Run(context.Background(), Env{OS: "windows", Arch: "amd64"}, Options{
				Action: "install", Backend: tc.backend,
			}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
				t.Fatalf("Run error = %v, want a mutual-exclusion error", err)
			}
		})
	}
}
