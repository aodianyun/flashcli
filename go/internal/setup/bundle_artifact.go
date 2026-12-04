package setup

import (
	"path/filepath"
	"sort"
)

// bundleWheel returns the packaged flashcli-bundle wheel, if present.
//
// Packages ship a prebuilt wheel so bundle venvs never build inside the
// root-owned /usr/local/share/flashcli tree: uv/pip build a local source
// directory in place, which fails with "Permission denied" when the
// flashserver service user owns neither the directory nor its contents.
func bundleWheel(dir string) string {
	for _, pattern := range []string{"flashcli_bundle-*.whl", "flashcli-bundle-*.whl"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil || len(matches) == 0 {
			continue
		}
		sort.Strings(matches)
		return matches[len(matches)-1]
	}
	return ""
}
