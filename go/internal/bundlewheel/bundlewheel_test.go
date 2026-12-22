package bundlewheel

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func writeWheel(t *testing.T, path, body string) {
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
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSelectsNewestVersionAcrossNameForms(t *testing.T) {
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
	if got, want := filepath.Base(Select(dir)), "flashcli_bundle-0.10.0-py3-none-any.whl"; got != want {
		t.Fatalf("Select = %q, want %q", got, want)
	}

	hyphen := t.TempDir()
	name := "flashcli-bundle-1.2.3-py3-none-any.whl"
	if err := os.WriteFile(filepath.Join(hyphen, name), []byte("wheel"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Select(hyphen); filepath.Base(got) != name {
		t.Fatalf("Select hyphen = %q, want %q", got, name)
	}
}

func TestValidateWheelMetadata(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.whl")
	writeWheel(t, good, "Wheel-Version: 1.0\nTag: py3-none-any\n")
	if err := Validate(good); err != nil {
		t.Fatalf("valid wheel rejected: %v", err)
	}

	empty := filepath.Join(dir, "empty.whl")
	writeWheel(t, empty, "")
	if err := Validate(empty); err == nil {
		t.Fatal("wheel with empty WHEEL metadata was accepted")
	}

	truncated := filepath.Join(dir, "truncated.whl")
	if err := os.WriteFile(truncated, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Validate(truncated); err == nil {
		t.Fatal("truncated wheel was accepted")
	}
}
