package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssetNames(t *testing.T) {
	linux := Env{OS: "linux", Arch: "amd64"}
	got := assetNames(linux, Options{Action: "install", Agent: true})
	for _, want := range []string{"flashcli-linux-amd64", "flashserver-linux-amd64", "flashserver-setup-linux-amd64", "flashserver-agent-linux-amd64"} {
		if !contains(got, want) {
			t.Fatalf("install names missing %q: %v", want, got)
		}
	}
	if got := assetNames(linux, Options{Action: "repair"}); len(got) != 0 {
		t.Fatalf("repair names = %v", got)
	}
	win := assetNames(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Agent: true})
	if !contains(win, "flashserver-agent-windows-amd64.exe") || contains(win, "flashserver-setup-windows-amd64.exe") {
		t.Fatalf("windows names = %v", win)
	}
	// An arm64 Windows host runs an arm64 WSL2 distro, so the payload it asks
	// for is the arm64 pair: the Linux binaries must match the Windows agent.
	winArm := assetNames(Env{OS: "windows", Arch: "arm64"}, Options{Action: "install", Agent: true})
	for _, want := range []string{"flashcli-linux-arm64", "flashserver-linux-arm64", "flashserver-agent-windows-arm64.exe"} {
		if !contains(winArm, want) {
			t.Fatalf("windows/arm64 names missing %q: %v", want, winArm)
		}
	}
}

// The Inno payload renames the Windows setup/agent pair; the alias lookup must
// work for every Windows arch, not only amd64 (an arm64 install failed with
// "missing local assets ... flashserver-agent-windows-arm64.exe").
func TestAssetAliasesCoverEveryWindowsArch(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		agent := "flashserver-agent-windows-" + arch + ".exe"
		if got := assetAliases(agent); !contains(got, "flashserver-agent.exe") {
			t.Fatalf("%s aliases = %v, want flashserver-agent.exe", agent, got)
		}
		setup := "flashserver-setup-windows-" + arch + ".exe"
		if got := assetAliases(setup); !contains(got, "flashserver-setup.exe") {
			t.Fatalf("%s aliases = %v, want flashserver-setup.exe", setup, got)
		}
		linux := "flashcli-linux-" + arch
		if got := assetAliases(linux); !contains(got, "flashcli") {
			t.Fatalf("%s aliases = %v, want flashcli", linux, got)
		}
	}
}

func TestAssetsPresentAcceptsRenamedPayload(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"flashcli-linux-arm64", "flashserver-linux-arm64", "flashserver-agent.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	names := assetNames(Env{OS: "windows", Arch: "arm64"}, Options{Action: "install", Agent: true})
	if missing := missingAssets(dir, names); len(missing) > 0 {
		t.Fatalf("renamed arm64 payload reported missing: %v", missing)
	}
}

func TestUbuntuRootfsNameFollowsHostArch(t *testing.T) {
	if got := ubuntuRootfsName("arm64"); got != "noble-server-cloudimg-arm64-root.tar.xz" {
		t.Fatalf("arm64 rootfs = %q", got)
	}
	if got := ubuntuRootfsName("amd64"); got != "noble-server-cloudimg-amd64-root.tar.xz" {
		t.Fatalf("amd64 rootfs = %q", got)
	}
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestAssetsPresentAcceptsRenamedWindowsPayload(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"flashserver-setup.exe",
		"flashserver-agent.exe",
		"flashcli-linux-amd64",
		"flashserver-linux-amd64",
		"flashcli-bundle.tar.gz",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	names := assetNames(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Agent: true})
	if !assetsPresent(dir, names) {
		t.Fatalf("renamed Windows payload was not recognized: %v", names)
	}
}

func TestCheckAssetsWithRenamedWindowsPayload(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"flashserver-setup.exe",
		"flashserver-agent.exe",
		"flashcli-linux-amd64",
		"flashserver-linux-amd64",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	opts := Options{Action: "install", Agent: true, BinDir: dir}
	if err := CheckAssets(Env{OS: "windows", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("CheckAssets: %v", err)
	}
	if !strings.Contains(out.String(), "assets ok:") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestRequireLocalAssetsAcceptsShortNames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"flashcli", "flashserver", "flashserver-setup"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("local"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := requireLocalAssets(Env{OS: "linux", Arch: "amd64"}, Options{Action: "install", BinDir: dir}); err != nil {
		t.Fatalf("requireLocalAssets: %v", err)
	}

	// The Windows installer payload renames the setup/agent pair, so the check
	// must accept the short names on every Windows arch (an arm64 install
	// aborted with "missing local assets ... flashserver-agent-windows-arm64.exe"
	// when only the amd64 pair was known).
	win := t.TempDir()
	for _, name := range []string{"flashcli-linux-arm64", "flashserver-linux-arm64", "flashserver-agent.exe"} {
		if err := os.WriteFile(filepath.Join(win, name), []byte("local"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	winEnv := Env{OS: "windows", Arch: "arm64"}
	winOpts := Options{Action: "install", Agent: true, BinDir: win}
	if err := requireLocalAssets(winEnv, winOpts); err != nil {
		t.Fatalf("requireLocalAssets(windows/arm64): %v", err)
	}
}

func TestRequireLocalAssetsRejectsMissingPayload(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "flashcli"), []byte("local"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := requireLocalAssets(Env{OS: "linux", Arch: "amd64"}, Options{Action: "install", BinDir: dir})
	if err == nil || !strings.Contains(err.Error(), "flashserver-linux-amd64") {
		t.Fatalf("error = %v, want a missing-payload refusal", err)
	}
}
