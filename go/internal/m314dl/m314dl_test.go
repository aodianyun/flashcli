package m314dl

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/testutil"
)

func TestAtLeast(t *testing.T) {
	cases := []struct {
		version, min string
		want         bool
	}{
		{"0.3.19", "0.3.19", true},
		{"0.4.0", "0.3.19", true},
		{"0.3.18", "0.3.19", false},
		{"dev", "0.3.19", true},
		{"v0.3.19", "0.3.19", true},
	}
	for _, c := range cases {
		if got := AtLeast(c.version, c.min); got != c.want {
			t.Errorf("AtLeast(%q, %q) = %v, want %v", c.version, c.min, got, c.want)
		}
	}
}

func TestAssetName(t *testing.T) {
	cases := []struct {
		name, goos, goarch, want string
	}{
		{"linux-amd64", "linux", "amd64", "m314dl_0.3.19_linux_amd64.tar.gz"},
		{"linux-arm", "linux", "arm", "m314dl_0.3.19_linux_armv7.tar.gz"},
		{"windows-amd64", "windows", "amd64", "m314dl_0.3.19_windows_amd64.zip"},
		{"darwin-arm64", "darwin", "arm64", "m314dl_0.3.19_darwin_arm64.tar.gz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := assetNameFor("0.3.19", tc.goos, tc.goarch)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("assetNameFor = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBasesOrder(t *testing.T) {
	t.Setenv("FLASHCLI_M314DL_BASE", "https://mirror.example/tools, https://second.example/tools/")

	// Domestic mirrors off: upstream GitHub first, Gitee as fallback.
	t.Setenv("FLASHCLI_USE_MIRROR", "0")
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	got := bases("0.3.19")
	if len(got) != 4 {
		t.Fatalf("bases = %v, want 4 entries", got)
	}
	if got[0] != "https://mirror.example/tools" || got[1] != "https://second.example/tools" {
		t.Fatalf("custom bases not first: %v", got)
	}
	if !strings.Contains(got[2], "github.com/m314dev/m314dl") || !strings.Contains(got[3], "gitee.com/aodiansoft/flashcli-tools") {
		t.Fatalf("without mirrors want github then gitee: %v", got)
	}

	// Domestic mirrors on: Gitee first.
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "0")
	got = bases("0.3.19")
	if !strings.Contains(got[2], "gitee.com/aodiansoft/flashcli-tools") || !strings.Contains(got[3], "github.com/m314dev/m314dl") {
		t.Fatalf("with mirrors want gitee then github: %v", got)
	}
}

func TestFetchChecksums(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "abc123  m314dl_0.3.19_linux_amd64.tar.gz\n")
	}))
	defer srv.Close()
	sums, err := fetchChecksums(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if sums["m314dl_0.3.19_linux_amd64.tar.gz"] != "abc123" {
		t.Fatalf("checksums = %v", sums)
	}
}

func tarGz(t *testing.T, name string, body []byte, mode int64) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractTarGzBinary(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "m314dl.tar.gz")
	body := []byte("#!/bin/sh\necho m314dl 0.3.19\n")
	if err := os.WriteFile(archive, tarGz(t, "pkg/"+binaryName(), body, 0o755), 0o644); err != nil {
		t.Fatal(err)
	}
	bin, err := extractBinary(archive, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("extracted = %q", got)
	}
	testutil.AssertExecutable(t, bin)
}

func TestExtractZipBinary(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "m314dl.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(binaryName())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("fake")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := extractBinary(archive, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyFileRejectsMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "asset")
	if err := os.WriteFile(path, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("other"))
	if err := verifyFile(path, hex.EncodeToString(sum[:])); err == nil {
		t.Fatal("expected checksum mismatch")
	}
}

func TestPinnedSumCoversEveryReleaseAsset(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, goarch := range []string{"amd64", "arm64"} {
			ext := "tar.gz"
			if goos == "windows" {
				ext = "zip"
			}
			asset := fmt.Sprintf("m314dl_%s_%s_%s.%s", DefaultVersion, goos, goarch, ext)
			if checksums[asset] == "" {
				t.Errorf("no pinned sha256 for %s", asset)
			}
		}
	}
}
