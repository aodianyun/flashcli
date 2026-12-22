package runtime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/testutil"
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
	testutil.MakeDirLink(t, real, link)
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
	windowsPath := filepath.Join(root, "Scripts", "python.exe")
	unixPath := filepath.Join(root, "bin", "python3")
	for _, path := range []string{windowsPath, unixPath} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		goos string
		want string
	}{
		{"windows", windowsPath},
		{"linux", unixPath},
		{"darwin", unixPath},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			got, err := venvPythonFor(tc.goos, id)
			if err != nil || got != tc.want {
				t.Fatalf("venvPythonFor(%q) = %q, %v; want %q", tc.goos, got, err, tc.want)
			}
		})
	}
}
