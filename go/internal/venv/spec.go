package venv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/bundlewheel"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// Test seams for bundled-wheel discovery.
var (
	osExecutable = os.Executable
	homeDir      = paths.Home
)

// LoadInstallEnv applies ~/.flashcli/install.env (written by the installer),
// without overriding already-set env vars.
func LoadInstallEnv() {
	blob, err := os.ReadFile(filepath.Join(paths.Home(), "install.env"))
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(blob), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.Trim(strings.TrimSpace(line[eq+1:]), `"'`)
		if key != "" && val != "" {
			if _, exists := os.LookupEnv(key); !exists {
				_ = os.Setenv(key, val)
			}
		}
	}
}

// FlashcliBundleSpec resolves the pip spec for installing flashcli-bundle into a
// bundle venv (no PyPI publication). Mirrors flashcli_bundle.infer.deps.
//
// Order: FLASHCLI_BUNDLE_PIP_SPEC → local repo checkout → bundled wheel next to
// the executable or under FLASHCLI_HOME/lib → FLASHCLI_INSTALL_REPO/REF (git) →
// default GitHub repo.
func FlashcliBundleSpec() (string, error) {
	spec, _, err := FlashcliBundleSpecOrigin()
	return spec, err
}

// FlashcliBundleSpecOrigin returns the pip spec plus a human-readable origin
// describing where it will be installed from (for status output).
func FlashcliBundleSpecOrigin() (spec, origin string, err error) {
	LoadInstallEnv()
	if s := strings.TrimSpace(os.Getenv("FLASHCLI_BUNDLE_PIP_SPEC")); s != "" {
		return normalizeBundleSpec(s), "FLASHCLI_BUNDLE_PIP_SPEC=" + s, nil
	}
	if root, ok := localBundleRepo(); ok {
		dir := filepath.Join(root, "flashcli-bundle")
		return dir + "[infer]", "local checkout " + dir, nil
	}
	if wheel, ok := bundledBundleWheel(); ok {
		return wheel + "[infer]", "bundled wheel " + wheel, nil
	}
	repo := strings.TrimSpace(os.Getenv("FLASHCLI_INSTALL_REPO"))
	if repo == "" {
		repo = "https://github.com/aodianyun/flashcli.git"
	}
	ref := strings.TrimSpace(os.Getenv("FLASHCLI_INSTALL_REF"))
	if ref == "" {
		ref = "main"
	}
	s := fmt.Sprintf("flashcli-bundle[infer] @ git+%s@%s#subdirectory=flashcli-bundle", repo, ref)
	return s, fmt.Sprintf("git+%s@%s", repo, ref), nil
}

// normalizeBundleSpec appends the infer extra when FLASHCLI_BUNDLE_PIP_SPEC
// points at a local checkout without extras: installing the bare package would
// succeed but fail later with "No module named 'typer'" when the venv runs
// `python -m flashcli_bundle.infer`.
func normalizeBundleSpec(spec string) string {
	if strings.Contains(spec, "[") {
		return spec
	}
	dir := strings.TrimRight(spec, "/\\")
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		if _, err := os.Stat(filepath.Join(dir, "pyproject.toml")); err == nil {
			return dir + "[infer]"
		}
	}
	return spec
}

func localBundleRepo() (string, bool) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", false
	}
	for dir := cwd; ; {
		if hasPyproject(filepath.Join(dir, "flashcli-bundle")) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

func hasPyproject(dir string) bool {
	blob, err := os.ReadFile(filepath.Join(dir, "pyproject.toml"))
	if err != nil {
		return false
	}
	return strings.Contains(string(blob), `name = "flashcli-bundle"`)
}

// bundledBundleWheel finds a prebuilt protocol wheel shipped beside the
// executable (release download or extracted embed zip) or under
// FLASHCLI_HOME/lib. This lets a standalone Windows CLI install
// flashcli-bundle[infer] without a source checkout or GitHub access.
func bundledBundleWheel() (string, bool) {
	var dirs []string
	if exe, err := osExecutable(); err == nil {
		if resolved, rerr := filepath.Abs(exe); rerr == nil {
			exe = resolved
		}
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, filepath.Join(homeDir(), "lib"))
	seen := map[string]bool{}
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(dir))
		if seen[key] {
			continue
		}
		seen[key] = true
		if wheel := bundlewheel.Select(dir); wheel != "" {
			return wheel, true
		}
	}
	return "", false
}
