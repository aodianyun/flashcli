//go:build !windows

package pythonprovision

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestResolveEnvOverride(t *testing.T) {
	dir := t.TempDir()
	py := filepath.Join(dir, "python3.10")
	writeExecutable(t, py, "#!/bin/sh\necho \"(3, 10)\"\n")
	t.Setenv("FLASHCLI_PY310_BIN", py)
	got, ok := Resolve("310")
	if !ok || got != py {
		t.Fatalf("Resolve = %q, %v", got, ok)
	}
}

func makeTarGz(t *testing.T, entries map[string]string, symlinks map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	write := func(name string, mode int64, typeflag byte, content, link string) {
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: mode, Typeflag: typeflag, Size: int64(len(content)), Linkname: link,
		}); err != nil {
			t.Fatal(err)
		}
		if len(content) > 0 {
			if _, err := tw.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, content := range entries {
		write(name, 0o755, tar.TypeReg, content, "")
	}
	for name, link := range symlinks {
		write(name, 0o777, tar.TypeSymlink, "", link)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestInstallStandalone(t *testing.T) {
	tarball := makeTarGz(t,
		map[string]string{"python/bin/python3.10": "#!/bin/sh\necho \"(3, 10)\"\n"},
		map[string]string{"python/bin/python3": "python3.10"},
	)
	name := "cpython-3.10.20-20260602-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz"
	sum := fmt.Sprintf("%x", sha256.Sum256(tarball))
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/python-standalone.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"files":[{"py_minor":"310","triplet":"x86_64-unknown-linux-gnu","tag":"20260602","filename":%q,"url":%q,"sha256":%q,"size":%d}]}`,
			name, srv.URL+"/cpython.tar.gz", sum, len(tarball))
	})
	mux.HandleFunc("/cpython.tar.gz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(tarball)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	oldClient := HTTPClient
	HTTPClient = srv.Client()
	defer func() { HTTPClient = oldClient }()

	root := t.TempDir()
	t.Setenv("FLASHCLI_PYTHON_ROOT", root)
	t.Setenv("FLASHCLI_PYTHON_ENV", filepath.Join(root, "python-runtime.env"))
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "0")
	t.Setenv("FLASHCLI_PYTHON_MIRROR_BASE", srv.URL)
	t.Setenv("FLASHCLI_TEST_MACHINE", "amd64")
	t.Setenv("FLASHCLI_PY310_BIN", "")

	bin, err := InstallStandalone(context.Background(), "310", true)
	if err != nil {
		t.Fatalf("InstallStandalone: %v", err)
	}
	if !reportsMinor(bin, "310") {
		t.Fatalf("installed bin does not report 3.10: %s", bin)
	}
	if _, err := os.Stat(filepath.Join(root, "python-runtime.env")); err != nil {
		t.Fatalf("env file not written: %v", err)
	}
}

func TestInstallStandaloneRejectsChecksumMismatch(t *testing.T) {
	tarball := makeTarGz(t,
		map[string]string{"python/bin/python3.10": "#!/bin/sh\necho \"(3, 10)\"\n"},
		map[string]string{"python/bin/python3": "python3.10"},
	)
	name := "cpython-3.10.20-20260602-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz"
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/python-standalone.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"files":[{"py_minor":"310","triplet":"x86_64-unknown-linux-gnu","tag":"20260602","filename":%q,"url":%q,"sha256":%q,"size":%d}]}`,
			name, srv.URL+"/cpython.tar.gz", strings.Repeat("0", 64), len(tarball))
	})
	mux.HandleFunc("/cpython.tar.gz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(tarball)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	oldClient := HTTPClient
	HTTPClient = srv.Client()
	defer func() { HTTPClient = oldClient }()

	root := t.TempDir()
	t.Setenv("FLASHCLI_PYTHON_ROOT", root)
	t.Setenv("FLASHCLI_PYTHON_ENV", filepath.Join(root, "python-runtime.env"))
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "0")
	t.Setenv("FLASHCLI_PYTHON_MIRROR_BASE", srv.URL)
	t.Setenv("FLASHCLI_TEST_MACHINE", "amd64")
	t.Setenv("FLASHCLI_PY310_BIN", "")

	if _, err := InstallStandalone(context.Background(), "310", true); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("InstallStandalone error = %v, want a SHA256 mismatch", err)
	}
	if _, err := os.Stat(filepath.Join(root, "python-runtime.env")); !os.IsNotExist(err) {
		t.Fatal("a mismatched interpreter was recorded as installed")
	}
}
