// Package bundlewheel selects and validates the packaged flashcli-bundle
// protocol wheel. The setup installer and the CLI's bundle-venv source
// resolver must choose the same wheel, including when an upgrade leaves
// multiple versions under FLASHCLI_HOME/lib.
package bundlewheel

import (
	"archive/zip"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/version"
)

// Select returns the newest packaged flashcli-bundle wheel in dir, or "" when
// no wheel is present. Both the normalized and hyphenated wheel names are
// accepted.
func Select(dir string) string {
	for _, pattern := range []string{"flashcli_bundle-*.whl", "flashcli-bundle-*.whl"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil || len(matches) == 0 {
			continue
		}
		sort.SliceStable(matches, func(i, j int) bool {
			vi, vj := versionOf(matches[i]), versionOf(matches[j])
			if c := version.Compare(vi, vj); c != 0 {
				return c < 0
			}
			return matches[i] < matches[j]
		})
		return matches[len(matches)-1]
	}
	return ""
}

// Validate rejects a truncated or otherwise corrupt packaged wheel before it is
// installed. A machine crash during packaging/copying can otherwise leave a
// zip that opens but has empty metadata, which uv reports later as
// "Invalid Wheel-Version in WHEEL file: None".
func Validate(path string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("packaged flashcli-bundle wheel %s is corrupt: %w", filepath.Base(path), err)
	}
	defer z.Close()
	for _, f := range z.File {
		if !strings.HasSuffix(f.Name, ".dist-info/WHEEL") {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return fmt.Errorf("packaged flashcli-bundle wheel %s has unreadable WHEEL metadata: %w", filepath.Base(path), err)
		}
		blob, err := io.ReadAll(io.LimitReader(r, 1<<20))
		_ = r.Close()
		if err != nil {
			return fmt.Errorf("packaged flashcli-bundle wheel %s has unreadable WHEEL metadata: %w", filepath.Base(path), err)
		}
		if len(blob) == 0 || !strings.Contains(string(blob), "Wheel-Version:") {
			return fmt.Errorf("packaged flashcli-bundle wheel %s has invalid WHEEL metadata; reinstall the package", filepath.Base(path))
		}
		return nil
	}
	return fmt.Errorf("packaged flashcli-bundle wheel %s is missing WHEEL metadata; reinstall the package", filepath.Base(path))
}

// versionOf extracts the version segment from a wheel filename. Sorting raw
// names would pick 0.9.0 over 0.10.0 because "0.9" sorts after "0.10".
func versionOf(name string) string {
	base := filepath.Base(name)
	rest := strings.TrimPrefix(strings.TrimPrefix(base, "flashcli_bundle-"), "flashcli-bundle-")
	if idx := strings.IndexByte(rest, '-'); idx > 0 {
		return rest[:idx]
	}
	return rest
}
