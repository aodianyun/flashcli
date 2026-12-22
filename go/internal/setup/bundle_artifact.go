package setup

import (
	"github.com/aodianyun/flashcli/go/internal/bundlewheel"
)

// validateWheel rejects a truncated or otherwise corrupt packaged wheel before
// it is installed. The shared bundlewheel package keeps this in sync with the
// CLI's bundle-venv source resolver.
func validateWheel(path string) error {
	return bundlewheel.Validate(path)
}

// bundleWheel returns the packaged flashcli-bundle wheel, if present.
//
// Packages ship a prebuilt wheel so bundle venvs never build inside the
// root-owned /usr/local/share/flashcli tree: uv/pip build a local source
// directory in place, which fails with "Permission denied" when the
// flashserver service user owns neither the directory nor its contents.
func bundleWheel(dir string) string {
	return bundlewheel.Select(dir)
}
