//go:build !windows

package pythonprovision

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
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

func TestMatchAssetFromManifest(t *testing.T) {
	body := `{"files":[{"py_minor":"310","triplet":"x86_64-unknown-linux-gnu","tag":"20260602","filename":"cpython-3.10.0-20260602-x86_64-unknown-linux-gnu-install_only.tar.gz","url":"https://example/x.tar.gz","md5":"abc"}]}`
	var m standaloneManifest
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	asset, err := matchAsset(m, "310", "x86_64-unknown-linux-gnu")
	if err != nil {
		t.Fatal(err)
	}
	if asset.Filename == "" || asset.URL != "https://example/x.tar.gz" || asset.MD5 != "abc" {
		t.Fatalf("asset = %+v", asset)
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

func TestAssetFromGitHubFallsBackToReleaseAndChecksum(t *testing.T) {
	name := "cpython-3.10.20+20260602-x86_64-unknown-linux-gnu-install_only.tar.gz"
	sum := strings.Repeat("a", 64)
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/repos/astral-sh/python-build-standalone/releases/tags/20260602", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"assets":[
			{"name":%q,"browser_download_url":%q,"size":123},
			{"name":"SHA256SUMS","browser_download_url":%q,"size":99}
		]}`, name, srv.URL+"/asset", srv.URL+"/sums")
	})
	mux.HandleFunc("/sums", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, "%s  %s\n", sum, name)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	old := HTTPClient
	HTTPClient = srv.Client()
	defer func() { HTTPClient = old }()
	t.Setenv("FLASHCLI_PYTHON_STANDALONE_GITHUB_API", srv.URL)

	asset, err := assetFromGitHub(context.Background(), "310", "x86_64-unknown-linux-gnu", "20260602")
	if err != nil {
		t.Fatal(err)
	}
	if asset.Filename != name || asset.SHA256 != sum || asset.Size != 123 {
		t.Fatalf("asset = %+v", asset)
	}
}

func TestAssetFromGitHubRequiresChecksum(t *testing.T) {
	name := "cpython-3.10.20+20260602-x86_64-unknown-linux-gnu-install_only.tar.gz"
	cases := []struct {
		name     string
		withSums bool
		sumsBody string
		want     string
	}{
		{"no SHA256SUMS asset", false, "", "SHA256SUMS"},
		{"SHA256SUMS without the file", true, strings.Repeat("c", 64) + "  other.tar.gz\n", "no entry"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			var srv *httptest.Server
			mux.HandleFunc("/repos/astral-sh/python-build-standalone/releases/tags/20260602", func(w http.ResponseWriter, _ *http.Request) {
				assets := fmt.Sprintf(`{"name":%q,"browser_download_url":%q,"size":123}`, name, srv.URL+"/asset")
				if tc.withSums {
					assets += fmt.Sprintf(`,{"name":"SHA256SUMS","browser_download_url":%q,"size":99}`, srv.URL+"/sums")
				}
				_, _ = fmt.Fprintf(w, `{"assets":[%s]}`, assets)
			})
			if tc.withSums {
				mux.HandleFunc("/sums", func(w http.ResponseWriter, _ *http.Request) {
					_, _ = fmt.Fprint(w, tc.sumsBody)
				})
			}
			srv = httptest.NewServer(mux)
			defer srv.Close()
			old := HTTPClient
			HTTPClient = srv.Client()
			defer func() { HTTPClient = old }()
			t.Setenv("FLASHCLI_PYTHON_STANDALONE_GITHUB_API", srv.URL)

			_, err := assetFromGitHub(context.Background(), "310", "x86_64-unknown-linux-gnu", "20260602")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestAssetFromGiteeRequiresSHA256(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"files":[{"py_minor":"312","triplet":"x86_64-unknown-linux-gnu","tag":"20260602","filename":"python.tar.gz","url":"/asset","md5":"abc","size":123}]}`)
	}))
	defer srv.Close()
	old := HTTPClient
	HTTPClient = srv.Client()
	defer func() { HTTPClient = old }()
	t.Setenv("FLASHCLI_PYTHON_MIRROR_BASE", srv.URL)

	if _, err := assetFromGitee(context.Background(), "312", "x86_64-unknown-linux-gnu", "20260602"); err == nil || !strings.Contains(err.Error(), "no sha256") {
		t.Fatalf("error = %v, want a sha256 refusal", err)
	}
}

func newGiteeStub(t *testing.T, hits *int) *httptest.Server {
	t.Helper()
	name := "cpython-3.12.13-20260602-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz"
	sum := strings.Repeat("b", 64)
	mux := http.NewServeMux()
	mux.HandleFunc("/python-standalone.json", func(w http.ResponseWriter, _ *http.Request) {
		if hits != nil {
			*hits = *hits + 1
		}
		_, _ = fmt.Fprintf(w, `{"files":[{"py_minor":"312","triplet":"x86_64-unknown-linux-gnu","tag":"20260602","filename":%q,"url":"/asset","sha256":%q,"size":123}]}`, name, sum)
	})
	return httptest.NewServer(mux)
}

func newGitHubStub(t *testing.T, ok bool, hits *int) *httptest.Server {
	t.Helper()
	name := "cpython-3.12.13+20260602-x86_64-unknown-linux-gnu-install_only.tar.gz"
	sum := strings.Repeat("c", 64)
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/repos/astral-sh/python-build-standalone/releases/tags/20260602", func(w http.ResponseWriter, _ *http.Request) {
		if hits != nil {
			*hits = *hits + 1
		}
		if !ok {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, `{"assets":[
			{"name":%q,"browser_download_url":%q,"size":123},
			{"name":"SHA256SUMS","browser_download_url":%q,"size":99}
		]}`, name, srv.URL+"/asset", srv.URL+"/sums")
	})
	mux.HandleFunc("/sums", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, "%s  %s\n", sum, name)
	})
	srv = httptest.NewServer(mux)
	return srv
}

func TestResolveAssetPrefersGiteeWhenMirrorEnabled(t *testing.T) {
	var giteeHits, githubHits int
	gitee := newGiteeStub(t, &giteeHits)
	defer gitee.Close()
	github := newGitHubStub(t, true, &githubHits)
	defer github.Close()
	old := HTTPClient
	HTTPClient = gitee.Client()
	defer func() { HTTPClient = old }()

	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "0")
	t.Setenv("FLASHCLI_PYTHON_MIRROR_BASE", gitee.URL)
	t.Setenv("FLASHCLI_PYTHON_STANDALONE_GITHUB_API", github.URL)

	asset, err := ResolveAsset(context.Background(), "312", "x86_64-unknown-linux-gnu", "20260602")
	if err != nil {
		t.Fatal(err)
	}
	if asset.URL != gitee.URL+"/asset" || asset.SHA256 != strings.Repeat("b", 64) {
		t.Fatalf("asset = %+v", asset)
	}
	if githubHits != 0 {
		t.Fatalf("github was consulted %d times with mirrors on", githubHits)
	}
}

func TestResolveAssetPrefersGitHubWithoutMirror(t *testing.T) {
	var giteeHits, githubHits int
	gitee := newGiteeStub(t, &giteeHits)
	defer gitee.Close()
	github := newGitHubStub(t, true, &githubHits)
	defer github.Close()
	old := HTTPClient
	HTTPClient = github.Client()
	defer func() { HTTPClient = old }()

	t.Setenv("FLASHCLI_USE_MIRROR", "0")
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	t.Setenv("FLASHCLI_PYTHON_MIRROR_BASE", gitee.URL)
	t.Setenv("FLASHCLI_PYTHON_STANDALONE_GITHUB_API", github.URL)

	asset, err := ResolveAsset(context.Background(), "312", "x86_64-unknown-linux-gnu", "20260602")
	if err != nil {
		t.Fatal(err)
	}
	if asset.URL != github.URL+"/asset" || asset.SHA256 != strings.Repeat("c", 64) {
		t.Fatalf("asset = %+v", asset)
	}
	if giteeHits != 0 {
		t.Fatalf("gitee was consulted %d times without mirrors", giteeHits)
	}
}

func TestResolveAssetFallsBackToGitee(t *testing.T) {
	var giteeHits, githubHits int
	gitee := newGiteeStub(t, &giteeHits)
	defer gitee.Close()
	github := newGitHubStub(t, false, &githubHits)
	defer github.Close()
	old := HTTPClient
	HTTPClient = github.Client()
	defer func() { HTTPClient = old }()

	t.Setenv("FLASHCLI_USE_MIRROR", "0")
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	t.Setenv("FLASHCLI_PYTHON_MIRROR_BASE", gitee.URL)
	t.Setenv("FLASHCLI_PYTHON_STANDALONE_GITHUB_API", github.URL)

	asset, err := ResolveAsset(context.Background(), "312", "x86_64-unknown-linux-gnu", "20260602")
	if err != nil {
		t.Fatal(err)
	}
	if asset.URL != gitee.URL+"/asset" {
		t.Fatalf("asset = %+v", asset)
	}
	if githubHits == 0 || giteeHits == 0 {
		t.Fatalf("hits github=%d gitee=%d", githubHits, giteeHits)
	}
}
