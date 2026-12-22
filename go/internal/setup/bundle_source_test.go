package setup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallLinuxBundleSource(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "assets")
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	body := []byte(`name = "flashcli-bundle"` + "\n")
	if err := tw.WriteHeader(&tar.Header{Name: "flashcli-bundle/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "flashcli-bundle/pyproject.toml", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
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
	if err := os.WriteFile(filepath.Join(bin, "flashcli-bundle.tar.gz"), archive.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	bundleDir := filepath.Join(dir, "bundle-share")
	oldBundleDir := linuxBundleDir
	linuxBundleDir = bundleDir
	t.Cleanup(func() { linuxBundleDir = oldBundleDir })

	opts := Options{BinDir: bin, Home: home}
	i := installer{opts: opts, out: io.Discard}
	if err := installBundleSourceLinux(opts, i); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(bundleDir, "flashcli-bundle", "pyproject.toml")); err != nil {
		t.Fatalf("bundle was not extracted: %v", err)
	}
	env, err := os.ReadFile(filepath.Join(home, "install.env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(env), "FLASHCLI_BUNDLE_PIP_SPEC="+bundleDir+"/flashcli-bundle[infer]") {
		t.Fatalf("install.env = %q", env)
	}
}

func TestInstallLinuxBundleSourceRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "assets")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	body := []byte("pwned")
	if err := tw.WriteHeader(&tar.Header{Name: "../../escape.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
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
	if err := os.WriteFile(filepath.Join(bin, "flashcli-bundle.tar.gz"), archive.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	bundleDir := filepath.Join(dir, "bundle-share")
	oldBundleDir := linuxBundleDir
	linuxBundleDir = bundleDir
	t.Cleanup(func() { linuxBundleDir = oldBundleDir })

	opts := Options{BinDir: bin, Home: filepath.Join(dir, "home")}
	err := installBundleSourceLinux(opts, installer{opts: opts, out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "unsafe bundle path") {
		t.Fatalf("error = %v, want unsafe bundle path", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "escape.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("path traversal wrote outside the bundle dir")
	}
}

func TestInstallLinuxBundleWheel(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "assets")
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	wheel := "flashcli_bundle-0.3.3-py3-none-any.whl"
	writeTestWheel(t, filepath.Join(bin, wheel), "Wheel-Version: 1.0\nTag: py3-none-any\n")

	bundleDir := filepath.Join(dir, "bundle-share")
	oldBundleDir := linuxBundleDir
	linuxBundleDir = bundleDir
	t.Cleanup(func() { linuxBundleDir = oldBundleDir })
	// A stale source tree from an older payload must not survive.
	stale := filepath.Join(bundleDir, "flashcli-bundle", "src")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}

	opts := Options{BinDir: bin, Home: home}
	i := installer{opts: opts, out: io.Discard}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	// A previous install left blank lines behind; they must not accumulate.
	if err := os.WriteFile(filepath.Join(home, "install.env"), []byte("FLASHCLI_MIRROR=1\n\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := installBundleSourceLinux(opts, i); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(bundleDir, wheel)
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("wheel was not installed: %v", err)
	}
	if err := validateWheel(target); err != nil {
		t.Fatalf("installed wheel is invalid: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bundleDir, "flashcli-bundle")); !os.IsNotExist(err) {
		t.Fatalf("stale source tree still present: %v", err)
	}
	env, err := os.ReadFile(filepath.Join(home, "install.env"))
	if err != nil {
		t.Fatal(err)
	}
	want := "FLASHCLI_BUNDLE_PIP_SPEC=" + filepath.Join(bundleDir, wheel) + "[infer]"
	if !strings.Contains(string(env), want) {
		t.Fatalf("install.env = %q, want %q", env, want)
	}
	if strings.Count(string(env), "\n\n") != 0 {
		t.Fatalf("install.env accumulated blank lines: %q", env)
	}
}
