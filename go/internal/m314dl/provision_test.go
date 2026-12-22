package m314dl

import (
	"archive/zip"
	"bytes"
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
)

func TestMain(m *testing.M) {
	if os.Getenv("M314DL_TEST_HELPER") == "1" {
		fmt.Println("m314dl 0.3.19")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testExecutable(t *testing.T) []byte {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return blob
}

func zipBinary(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testArchive(t *testing.T, body []byte) (asset string, archive []byte) {
	t.Helper()
	var err error
	asset, err = assetName("0.0.9")
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(asset, ".zip") {
		return asset, zipBinary(t, binaryName(), body)
	}
	return asset, tarGz(t, binaryName(), body, 0o755)
}

func TestProvisionFromMirror(t *testing.T) {
	t.Setenv("M314DL_TEST_HELPER", "1")
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_M314DL_SHA256", "")
	asset, archive := testArchive(t, testExecutable(t))
	sum := sha256.Sum256(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + asset:
			_, _ = w.Write(archive)
		case "/checksums.txt":
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), asset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_M314DL_BASE", srv.URL)

	bin, err := Provision(context.Background(), "0.0.9", true)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(os.Getenv("FLASHCLI_HOME"), "tools", "m314dl", "0.0.9", binaryName())
	if bin != want {
		t.Fatalf("bin = %s, want %s", bin, want)
	}
	v, err := Version(context.Background(), bin)
	if err != nil {
		t.Fatal(err)
	}
	if v != "0.3.19" {
		t.Fatalf("version = %q", v)
	}
}

func TestProvisionRejectsBadChecksum(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	asset, archive := testArchive(t, []byte("m314dl payload"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + asset:
			_, _ = w.Write(archive)
		case "/checksums.txt":
			fmt.Fprintf(w, "%064d  %s\n", 0, asset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_M314DL_BASE", srv.URL)
	_, err := Provision(context.Background(), "0.0.9", true)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
}

func TestEnsurePrefersExplicitBinary(t *testing.T) {
	t.Setenv("M314DL_TEST_HELPER", "1")
	bin := filepath.Join(t.TempDir(), binaryName())
	if err := os.WriteFile(bin, testExecutable(t), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_M314DL_BIN", bin)
	got, err := Ensure(context.Background(), true, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != bin {
		t.Fatalf("Ensure = %s, want %s", got, bin)
	}
}
