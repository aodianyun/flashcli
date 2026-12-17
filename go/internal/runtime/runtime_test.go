package runtime

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"
)

// The local bundle id must canonicalize the path (resolve symlinks) so it
// matches flashcli_bundle.preset_ref.local_bundle_id.
func TestIDFromPathResolvesSymlinks(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		// Windows requires Developer Mode/admin for symlinks; still verify the
		// canonical-path id contract for the real directory.
		if goruntime.GOOS == "windows" {
			if got, want := IDFromPath(real, "b"), "b-local-"+digest(canonicalPath(real)); got != want {
				t.Fatalf("IDFromPath=%q want %q", got, want)
			}
			return
		}
		t.Fatalf("symlink unsupported: %v", err)
	}
	if IDFromPath(link, "b") != IDFromPath(real, "b") {
		t.Fatalf("symlink id %q != real id %q", IDFromPath(link, "b"), IDFromPath(real, "b"))
	}
	if got, want := IDFromPath(real, "b"), "b-local-"+digest(canonicalPath(real)); got != want {
		t.Fatalf("IDFromPath=%q want %q", got, want)
	}
}

func TestVenvPythonPlatformLayout(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIMES_DIR", t.TempDir())
	id := "demo-local-test"
	root := VenvDir(id)
	var path string
	if goruntime.GOOS == "windows" {
		path = filepath.Join(root, "Scripts", "python.exe")
	} else {
		path = filepath.Join(root, "bin", "python3")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := VenvPython(id)
	if err != nil || got != path {
		t.Fatalf("VenvPython = %q, %v; want %q", got, err, path)
	}
}
