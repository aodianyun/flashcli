package setup

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func writeTestWheel(t *testing.T, path, wheelBody string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("pkg-1.0.dist-info/WHEEL")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(wheelBody)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateWheel(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.whl")
	writeTestWheel(t, good, "Wheel-Version: 1.0\nTag: py3-none-any\n")
	if err := validateWheel(good); err != nil {
		t.Fatalf("valid wheel rejected: %v", err)
	}

	empty := filepath.Join(dir, "empty.whl")
	writeTestWheel(t, empty, "")
	if err := validateWheel(empty); err == nil {
		t.Fatal("wheel with empty WHEEL metadata was accepted")
	}

	truncated := filepath.Join(dir, "truncated.whl")
	if err := os.WriteFile(truncated, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateWheel(truncated); err == nil {
		t.Fatal("truncated wheel was accepted")
	}
}

func TestBundleWheelSelectsNewestVersion(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"flashcli_bundle-0.9.0-py3-none-any.whl",
		"flashcli_bundle-0.10.0-py3-none-any.whl",
		"flashcli_bundle-0.10.0-py3-none-any.whl.sig",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := filepath.Base(bundleWheel(dir)), "flashcli_bundle-0.10.0-py3-none-any.whl"; got != want {
		t.Fatalf("bundleWheel = %q, want %q", got, want)
	}
}

func TestBundleWheelFallsBackToHyphenName(t *testing.T) {
	dir := t.TempDir()
	name := "flashcli-bundle-1.2.3-py3-none-any.whl"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := bundleWheel(dir); filepath.Base(got) != name {
		t.Fatalf("bundleWheel = %q, want %q", got, name)
	}
}
