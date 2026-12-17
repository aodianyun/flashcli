//go:build windows

package venv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFlashcliBundleSpecWindowsPathWithSpaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dir with spaces", "flashcli-bundle")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\nname = \"flashcli-bundle\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", dir)
	spec, origin, err := FlashcliBundleSpecOrigin()
	if err != nil {
		t.Fatal(err)
	}
	if spec != dir+"[infer]" || origin == "" {
		t.Fatalf("spec=%q origin=%q", spec, origin)
	}
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", dir+"[infer]")
	if spec, _ := FlashcliBundleSpec(); spec != dir+"[infer]" {
		t.Fatalf("explicit spec = %q", spec)
	}
}
