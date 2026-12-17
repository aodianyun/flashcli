//go:build windows

package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIDFromPathCanonicalizesWindowsPathForms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo-bundle")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := IDFromPath(dir, "demo")
	for _, variant := range []string{
		strings.ReplaceAll(dir, `\`, `/`),
		dir + `\.`,
		filepath.Join(dir, "sub", ".."),
	} {
		if got := IDFromPath(variant, "demo"); got != want {
			t.Fatalf("IDFromPath(%q) = %q, want %q", variant, got, want)
		}
	}
}
