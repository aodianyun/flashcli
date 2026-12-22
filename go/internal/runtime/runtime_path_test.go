package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeLocalPathForms(t *testing.T) {
	for _, tc := range []struct {
		name string
		goos string
		in   string
		want string
	}{
		{"posix absolute", "linux", "/work/bundles/qwen_nvfp4", "/work/bundles/qwen_nvfp4"},
		{"posix clean", "linux", "/work//bundles/./sub/../qwen_nvfp4/", "/work/bundles/qwen_nvfp4"},
		{"posix relative", "linux", "bundles/../qwen_nvfp4", "qwen_nvfp4"},
		{"posix root parent", "linux", "/../qwen_nvfp4", "/qwen_nvfp4"},
		{"posix preserves backslash name", "linux", `/work/bundles/a\b`, `/work/bundles/a\b`},
		{"windows drive", "windows", `C:\work\bundles\qwen_nvfp4`, `C:\work\bundles\qwen_nvfp4`},
		{"windows forward slashes", "windows", "C:/work/bundles/qwen_nvfp4", `C:\work\bundles\qwen_nvfp4`},
		{"windows clean", "windows", `C:\work\\bundles\.\sub\..\qwen_nvfp4\`, `C:\work\bundles\qwen_nvfp4`},
		{"windows unc", "windows", `\\server\share\qwen_nvfp4`, `\\server\share\qwen_nvfp4`},
		{"windows unc forward slashes", "windows", "//server/share/qwen_nvfp4", `\\server\share\qwen_nvfp4`},
		{"windows unc clean", "windows", `\\server\share\sub\..\qwen_nvfp4`, `\\server\share\qwen_nvfp4`},
		{"windows relative", "windows", `bundles\qwen\..\other`, `bundles\other`},
		{"windows drive relative", "windows", `C:relative\..\x`, `C:x`},
		{"windows drive root", "windows", `C:\`, `C:\`},
		{"windows rooted", "windows", `\work\bundles\qwen_nvfp4`, `\work\bundles\qwen_nvfp4`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeLocalPathFor(tc.goos, tc.in); got != tc.want {
				t.Fatalf("normalizeLocalPathFor(%q, %q) = %q, want %q", tc.goos, tc.in, got, tc.want)
			}
		})
	}
}

func TestIDFromPathCanonicalizesLocalPathForms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo-bundle")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := IDFromPath(dir, "demo")
	for _, variant := range []string{
		filepath.ToSlash(dir),
		filepath.Join(dir, "."),
		filepath.Join(dir, "sub", ".."),
	} {
		if got := IDFromPath(variant, "demo"); got != want {
			t.Fatalf("IDFromPath(%q) = %q, want %q", variant, got, want)
		}
	}
}

func TestVenvPythonMissingRuntime(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIMES_DIR", t.TempDir())
	if got, err := VenvPython("missing"); err == nil || got != "" {
		t.Fatalf("VenvPython(missing) = %q, %v, want empty path and error", got, err)
	}
}
