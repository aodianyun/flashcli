package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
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
	got = assetNames(linux, Options{Action: "upgrade"})
	if contains(got, "flashserver-agent-linux-amd64") || !contains(got, "flashserver-setup-linux-amd64") {
		t.Fatalf("upgrade names = %v", got)
	}
	got = assetNames(linux, Options{Action: "upgrade-agent"})
	if len(got) != 2 || !contains(got, "flashserver-agent-linux-amd64") || !contains(got, "flashserver-setup-linux-amd64") {
		t.Fatalf("upgrade-agent names = %v", got)
	}
	if got := assetNames(linux, Options{Action: "repair"}); len(got) != 0 {
		t.Fatalf("repair names = %v", got)
	}
	win := assetNames(Env{OS: "windows", Arch: "amd64"}, Options{Action: "install", Agent: true})
	if !contains(win, "flashserver-agent-windows-amd64.exe") || contains(win, "flashserver-setup-windows-amd64.exe") {
		t.Fatalf("windows names = %v", win)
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

func TestEnsureAssetBinariesLocal(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"flashcli", "flashserver", "flashserver-setup"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("local"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{Action: "install", BinDir: dir}
	cleanup, err := ensureAssetBinaries(context.Background(), Env{OS: "linux", Arch: "amd64"}, &opts, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if opts.BinDir != dir {
		t.Fatalf("BinDir = %q", opts.BinDir)
	}
}

func TestEnsureAssetBinariesDownload(t *testing.T) {
	remote := map[string][]byte{
		"flashcli-linux-amd64":          []byte("cli"),
		"flashserver-linux-amd64":       []byte("server"),
		"flashserver-setup-linux-amd64": []byte("setup"),
	}
	var sums string
	for name, data := range remote {
		sum := sha256.Sum256(data)
		sums += hex.EncodeToString(sum[:]) + "  " + name + "\n"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1.0.0/sha256sums.txt" {
			_, _ = io.WriteString(w, sums)
			return
		}
		name := filepath.Base(r.URL.Path)
		data, ok := remote[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	opts := Options{
		Action:         "install",
		BinDir:         t.TempDir(),
		ReleaseBase:    srv.URL,
		ReleaseAPI:     srv.URL + "/api",
		ReleaseVersion: "1.0.0",
	}
	cleanup, err := ensureAssetBinaries(context.Background(), Env{OS: "linux", Arch: "amd64"}, &opts, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	local := map[string][]byte{
		"flashcli-linux-amd64":          []byte("cli"),
		"flashserver-linux-amd64":       []byte("server"),
		"flashserver-setup-linux-amd64": []byte("setup"),
	}
	for name, want := range local {
		got, err := os.ReadFile(filepath.Join(opts.BinDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Fatalf("%s = %q", name, got)
		}
	}
}
