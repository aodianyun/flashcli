package venv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeInstallEnv(t *testing.T, body string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	if body != "" {
		if err := os.WriteFile(filepath.Join(home, "install.env"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func readInstallEnv(t *testing.T, home string) string {
	t.Helper()
	blob, err := os.ReadFile(filepath.Join(home, "install.env"))
	if err != nil {
		t.Fatal(err)
	}
	return string(blob)
}

func TestPinInstallRefRewritesBranch(t *testing.T) {
	home := writeInstallEnv(t, "FLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git\nFLASHCLI_INSTALL_REF=main\n")
	if err := PinInstallRef("1.0.12.20261130"); err != nil {
		t.Fatal(err)
	}
	got := readInstallEnv(t, home)
	if !strings.Contains(got, "FLASHCLI_INSTALL_REF=v1.0.12.20261130") {
		t.Fatalf("install.env not pinned: %q", got)
	}
	if strings.Contains(got, "FLASHCLI_INSTALL_REF=main") {
		t.Fatalf("branch ref kept: %q", got)
	}
	if !strings.Contains(got, "FLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git") {
		t.Fatalf("repo line lost: %q", got)
	}
}

func TestPinInstallRefAppendsWhenMissing(t *testing.T) {
	home := writeInstallEnv(t, "FLASHCLI_INSTALL_REPO=https://github.com/aodianyun/flashcli.git\n")
	if err := PinInstallRef("v1.0.12.20261130"); err != nil {
		t.Fatal(err)
	}
	got := readInstallEnv(t, home)
	if !strings.Contains(got, "FLASHCLI_INSTALL_REF=v1.0.12.20261130") {
		t.Fatalf("ref not appended: %q", got)
	}
}

func TestPinInstallRefLeavesPinnedFileUntouched(t *testing.T) {
	body := "FLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git\nFLASHCLI_INSTALL_REF=v1.0.12.20261130\n"
	home := writeInstallEnv(t, body)
	if err := PinInstallRef("1.0.12.20261130"); err != nil {
		t.Fatal(err)
	}
	if got := readInstallEnv(t, home); got != body {
		t.Fatalf("pinned install.env rewritten: %q", got)
	}
}

func TestPinInstallRefLeavesSourceInstall(t *testing.T) {
	body := "FLASHCLI_BUNDLE_PIP_SPEC=/opt/flashcli/flashcli-bundle[infer]\nFLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git\nFLASHCLI_INSTALL_REF=main\n"
	home := writeInstallEnv(t, body)
	if err := PinInstallRef("1.0.12.20261130"); err != nil {
		t.Fatal(err)
	}
	if got := readInstallEnv(t, home); got != body {
		t.Fatalf("source install rewritten: %q", got)
	}
}

func TestPinInstallRefIgnoresDevAndMissingFile(t *testing.T) {
	home := writeInstallEnv(t, "FLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git\nFLASHCLI_INSTALL_REF=main\n")
	if err := PinInstallRef("dev"); err != nil {
		t.Fatal(err)
	}
	if got := readInstallEnv(t, home); !strings.Contains(got, "FLASHCLI_INSTALL_REF=main") {
		t.Fatalf("dev build rewritten: %q", got)
	}

	missing := t.TempDir()
	t.Setenv("FLASHCLI_HOME", missing)
	if err := PinInstallRef("1.0.12.20261130"); err != nil {
		t.Fatalf("missing install.env should be a no-op: %v", err)
	}
	if _, err := os.Stat(filepath.Join(missing, "install.env")); !os.IsNotExist(err) {
		t.Fatalf("install.env should not be created: %v", err)
	}
}

func TestDropLocalBundleSpecSwitchesToReleaseWheel(t *testing.T) {
	body := "FLASHCLI_BUNDLE_PIP_SPEC=/opt/flashcli/flashcli-bundle[infer]\nFLASHCLI_INSTALL_REPO=https://github.com/aodianyun/flashcli.git\nFLASHCLI_INSTALL_REF=main\n"
	home := writeInstallEnv(t, body)
	if err := DropLocalBundleSpec(); err != nil {
		t.Fatal(err)
	}
	got := readInstallEnv(t, home)
	if strings.Contains(got, "FLASHCLI_BUNDLE_PIP_SPEC=") {
		t.Fatalf("source pip spec kept: %q", got)
	}
	if !strings.Contains(got, "FLASHCLI_INSTALL_REPO=") || !strings.Contains(got, "FLASHCLI_INSTALL_REF=main") {
		t.Fatalf("unrelated install.env lines lost: %q", got)
	}
	if err := PinInstallRef("1.2.5.20261224"); err != nil {
		t.Fatal(err)
	}
	if got := readInstallEnv(t, home); !strings.Contains(got, "FLASHCLI_INSTALL_REF=v1.2.5.20261224") {
		t.Fatalf("release ref not pinned after source switch: %q", got)
	}
}
