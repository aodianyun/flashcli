package venv

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

// PinInstallRef rewrites ~/.flashcli/install.env so a release install fetches
// flashcli-bundle from the installed release tag instead of a moving branch.
//
// Source installs and the Windows bundled installer write
// FLASHCLI_BUNDLE_PIP_SPEC (a local checkout), so they are left untouched. The
// rewrite is atomic and preserves every other line (repo URL, mirror settings).
func PinInstallRef(releaseVersion string) error {
	v := strings.TrimPrefix(strings.TrimSpace(releaseVersion), "v")
	if v == "" || v == "dev" {
		return nil
	}
	file := filepath.Join(paths.Home(), "install.env")
	blob, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	lines := strings.Split(string(blob), "\n")
	hasSpec, hasRepo, hasRef, changed := false, false, false, false
	want := "FLASHCLI_INSTALL_REF=v" + v
	for i, line := range lines {
		switch {
		case strings.HasPrefix(strings.TrimSpace(line), "FLASHCLI_BUNDLE_PIP_SPEC="):
			hasSpec = true
		case strings.HasPrefix(strings.TrimSpace(line), "FLASHCLI_INSTALL_REPO="):
			hasRepo = true
		case strings.HasPrefix(strings.TrimSpace(line), "FLASHCLI_INSTALL_REF="):
			hasRef = true
			if strings.TrimSpace(line) != want {
				lines[i] = want
				changed = true
			}
		}
	}
	if hasSpec || !hasRepo {
		return nil
	}
	if !hasRef {
		if n := len(lines); n > 0 && lines[n-1] == "" {
			lines = append(lines[:n-1], want, "")
		} else {
			lines = append(lines, want)
		}
		changed = true
	}
	if !changed {
		return nil
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
