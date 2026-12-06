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

func TestReleaseSourceOrder(t *testing.T) {
	on := releaseSources(true)
	if len(on) != 2 || !strings.Contains(on[0].base, "gitee.com") || !strings.Contains(on[1].base, "github.com") {
		t.Fatalf("mirrors on order = %+v", on)
	}
	off := releaseSources(false)
	if len(off) != 2 || !strings.Contains(off[0].base, "github.com") || !strings.Contains(off[1].base, "gitee.com") {
		t.Fatalf("mirrors off order = %+v", off)
	}
}

func TestDownloadAssetsFallsBackToSecondSource(t *testing.T) {
	data := []byte("cli")
	sum := sha256.Sum256(data)
	sums := hex.EncodeToString(sum[:]) + "  flashcli-linux-amd64\n"
	bad := httptest.NewServer(http.NotFoundHandler())
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0.0/sha256sums.txt":
			_, _ = io.WriteString(w, sums)
		case "/v1.0.0/flashcli-linux-amd64":
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer good.Close()

	dir := t.TempDir()
	err := downloadAssetsFrom(context.Background(), good.Client(), []releaseSource{
		{base: bad.URL, api: bad.URL},
		{base: good.URL, api: good.URL},
	}, "1.0.0", []string{"flashcli-linux-amd64"}, dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "flashcli-linux-amd64"))
	if err != nil || string(got) != "cli" {
		t.Fatalf("downloaded = %q, err=%v", got, err)
	}
}

func TestDownloadReleaseRejectsMissingChecksum(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "sha256sums.txt") {
			_, _ = io.WriteString(w, strings.Repeat("0", 64)+"  other\n")
			return
		}
		_, _ = io.WriteString(w, "cli")
	}))
	defer srv.Close()

	dir := t.TempDir()
	err := downloadRelease(context.Background(), srv.Client(), srv.URL, "1.0.0", []string{"flashcli-linux-amd64"}, dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "not found in") {
		t.Fatalf("error = %v, want a missing-checksum refusal", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "flashcli-linux-amd64")); !os.IsNotExist(statErr) {
		t.Fatalf("unverified asset was written")
	}
}

func TestDownloadReleaseRejectsBadChecksum(t *testing.T) {
	sums := strings.Repeat("0", 64) + "  flashcli-linux-amd64\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "sha256sums.txt") {
			_, _ = io.WriteString(w, sums)
			return
		}
		_, _ = io.WriteString(w, "tampered")
	}))
	defer srv.Close()

	dir := t.TempDir()
	err := downloadRelease(context.Background(), srv.Client(), srv.URL, "1.0.0", []string{"flashcli-linux-amd64"}, dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("error = %v, want a checksum mismatch", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "flashcli-linux-amd64")); !os.IsNotExist(statErr) {
		t.Fatalf("tampered asset was written")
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
