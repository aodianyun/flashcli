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
	for _, want := range []string{"flashserver-linux-amd64", "flashserver-setup-linux-amd64", "flashserver-agent-linux-amd64"} {
		if !contains(got, want) {
			t.Fatalf("install names missing %q: %v", want, got)
		}
	}
	if contains(got, "flashcli-linux-amd64") {
		t.Fatalf("Linux payload must not require a bundled flashcli: %v", got)
	}
	if got := assetNames(linux, Options{Action: "repair"}); len(got) != 0 {
		t.Fatalf("repair names = %v", got)
	}
	win := assetNames(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Agent: true})
	if !contains(win, "flashserver-agent-windows-amd64.exe") || contains(win, "flashserver-setup-windows-amd64.exe") {
		t.Fatalf("windows names = %v", win)
	}
	for _, want := range []string{"flashserver-windows-amd64.exe"} {
		if !contains(win, want) {
			t.Fatalf("native windows names missing %q: %v", want, win)
		}
	}
	if contains(win, "flashcli-windows-amd64.exe") {
		t.Fatalf("native Windows payload must not require a bundled flashcli: %v", win)
	}
	wsl := assetNames(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Agent: true, Backend: "wsl"})
	if !contains(wsl, "flashserver-agent-windows-amd64.exe") || !contains(wsl, "flashserver-linux-amd64") {
		t.Fatalf("wsl windows names = %v", wsl)
	}
	if contains(wsl, "flashcli-linux-amd64") {
		t.Fatalf("WSL payload must not require a bundled flashcli: %v", wsl)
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
		"flashserver-linux-amd64",
		"flashcli-bundle.tar.gz",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	names := assetNames(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Agent: true, Backend: "wsl"})
	if !assetsPresent(dir, names) {
		t.Fatalf("renamed Windows WSL payload was not recognized: %v", names)
	}
}

func TestCheckAssetsWithRenamedWindowsPayload(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"flashserver-setup.exe",
		"flashserver-agent.exe",
		"flashserver-linux-amd64",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	opts := Options{Action: "install", Agent: true, BinDir: dir, Backend: "wsl"}
	if err := CheckAssets(Env{OS: "windows", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("CheckAssets: %v", err)
	}
	if !strings.Contains(out.String(), "assets ok:") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestRequireLocalAssetsAcceptsShortNames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"flashserver", "flashserver-setup"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("local"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := requireLocalAssets(Env{OS: "linux", Arch: "amd64"}, Options{Action: "install", BinDir: dir}); err != nil {
		t.Fatalf("requireLocalAssets: %v", err)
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
