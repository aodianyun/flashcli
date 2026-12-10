package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/selfupdate"
)

func sha256hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestUpgradeInstallsVerifiedBinary(t *testing.T) {
	payload := []byte("#!/bin/sh\necho hi\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), "flashcli")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	code := Main([]string{"upgrade", "--url", srv.URL + "/bin", "--sha256", sha256hex(payload), "--target", target})
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	got, _ := os.ReadFile(target)
	if string(got) != string(payload) {
		t.Fatalf("target not replaced: %q", got)
	}
}

func TestUpgradeRejectsBadChecksum(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("payload"))
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), "flashcli")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	code := Main([]string{"upgrade", "--url", srv.URL, "--sha256", "deadbeef", "--target", target})
	if code == 0 {
		t.Fatal("expected non-zero exit")
	}
	if got, _ := os.ReadFile(target); string(got) != "old" {
		t.Fatalf("target should be untouched: %q", got)
	}
}

func TestUpgradeRequiresChecksumUnlessInsecure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("payload"))
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), "flashcli")
	if code := Main([]string{"upgrade", "--url", srv.URL, "--target", target}); code == 0 {
		t.Fatal("expected refusal without checksum")
	}
	if code := Main([]string{"upgrade", "--url", srv.URL, "--insecure", "--target", target}); code != 0 {
		t.Fatalf("insecure install exit = %d", code)
	}
}

func TestUpgradePinsInstalledVersion(t *testing.T) {
	payload := []byte("#!/bin/sh\necho hi\n")
	asset := selfupdate.AssetName(goruntime.GOOS, goruntime.GOARCH)
	sums := fmt.Sprintf("%s  %s\n", sha256hex(payload), asset)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.2.3/" + asset:
			_, _ = w.Write(payload)
		case "/v1.2.3/sha256sums.txt":
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	installEnv := filepath.Join(home, "install.env")
	if err := os.WriteFile(installEnv, []byte("FLASHCLI_INSTALL_REPO=https://github.com/aodianyun/flashcli\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "flashcli")
	if code := Main([]string{"upgrade", "--version", "v1.2.3", "--base-url", srv.URL, "--target", target}); code != 0 {
		t.Fatalf("upgrade exit = %d", code)
	}
	got, err := os.ReadFile(installEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "FLASHCLI_INSTALL_REF=v1.2.3") {
		t.Fatalf("install.env was not pinned to the installed release:\n%s", got)
	}
}

func TestUpgradeCheck(t *testing.T) {
	cmd := New()
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"upgrade", "--check", "--version", "v9.9.9"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("upgrade --check: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "latest:  v9.9.9") {
		t.Fatalf("unexpected check output:\n%s", out.String())
	}
}

func TestUpgradeExplicitURLDoesNotPinInstallEnv(t *testing.T) {
	payload := []byte("#!/bin/sh\necho hi\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	installEnv := filepath.Join(home, "install.env")
	if err := os.WriteFile(installEnv, []byte("FLASHCLI_INSTALL_REPO=https://github.com/aodianyun/flashcli\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "flashcli")
	if code := Main([]string{"upgrade", "--url", srv.URL, "--sha256", sha256hex(payload), "--target", target}); code != 0 {
		t.Fatalf("upgrade exit = %d", code)
	}
	got, err := os.ReadFile(installEnv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "FLASHCLI_INSTALL_REF=") {
		t.Fatalf("explicit --url must not pin install.env:\n%s", got)
	}
}

func TestReleaseDefaultsFollowMirrorMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "")
	base, api := releaseDefaults()
	if base != giteeReleaseBase || api != giteeReleaseAPI {
		t.Fatalf("mirror defaults = %q %q", base, api)
	}

	t.Setenv("FLASHCLI_USE_MIRROR", "")
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	base, api = releaseDefaults()
	if base != defaultReleaseBase || api != defaultReleaseAPI {
		t.Fatalf("non-mirror defaults = %q %q", base, api)
	}
}

func TestReleaseDefaultsUseMirrorEnvFile(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "mirror.env"), []byte("FLASHCLI_USE_MIRROR=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_USE_MIRROR", "")
	t.Setenv("FLASHCLI_NO_MIRROR", "")
	base, api := releaseDefaults()
	if base != giteeReleaseBase || api != giteeReleaseAPI {
		t.Fatalf("mirror.env defaults = %q %q", base, api)
	}
}
