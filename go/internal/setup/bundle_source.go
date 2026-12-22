package setup

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// linuxBundleDir is a variable so tests can redirect extraction.
var linuxBundleDir = "/usr/local/share/flashcli"

// installBundleSourceLinux installs the packaged flashcli-bundle wheel and
// points FLASHCLI_BUNDLE_PIP_SPEC at it, so bundle venvs do not need a git
// checkout of the repository. A source tarball from an older payload is still
// supported as a fallback. The file mechanics are shared; the Linux installer
// calls it with its layout.
func installBundleSourceLinux(opts Options, i installer) error {
	destDir := linuxBundleDir
	if wheel := bundleWheel(opts.BinDir); wheel != "" {
		if err := validateWheel(wheel); err != nil {
			return err
		}
		name := filepath.Base(wheel)
		target := filepath.Join(destDir, name)
		if !opts.DryRun {
			if err := os.MkdirAll(destDir, 0o755); err != nil {
				return err
			}
			blob, err := os.ReadFile(wheel)
			if err != nil {
				return err
			}
			// Write via a temporary file and rename so a crash can never leave a
			// truncated wheel at the path uv installs from.
			tmp := target + ".tmp"
			if err := os.WriteFile(tmp, blob, 0o644); err != nil {
				return err
			}
			if err := os.Rename(tmp, target); err != nil {
				_ = os.Remove(tmp)
				return err
			}
			// Older payloads extracted a source tree here; drop it so nothing
			// keeps using the in-place build path.
			_ = os.RemoveAll(filepath.Join(destDir, "flashcli-bundle"))
		}
		return writeBundleSpecLinux(opts, i, target+"[infer]", "bundled flashcli-bundle wheel")
	}
	src := filepath.Join(opts.BinDir, "flashcli-bundle.tar.gz")
	if _, err := os.Stat(src); err != nil {
		i.printf("warn: %s not found; bundle venvs fall back to FLASHCLI_INSTALL_REPO\n", src)
		return nil
	}
	if !opts.DryRun {
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return err
		}
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", src, err)
		}
		name := filepath.Clean(hdr.Name)
		if name == "." || filepath.IsAbs(name) || strings.HasPrefix(name, ".."+string(filepath.Separator)) || name == ".." {
			return fmt.Errorf("unsafe bundle path %q", hdr.Name)
		}
		target := filepath.Join(destDir, name)
		if opts.DryRun {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			if err := os.Chmod(target, mode); err != nil {
				return err
			}
		}
	}
	if opts.DryRun {
		return nil
	}

	return writeBundleSpecLinux(opts, i, destDir+"/flashcli-bundle[infer]", "bundled flashcli-bundle source")
}

// writeBundleSpecLinux writes FLASHCLI_BUNDLE_PIP_SPEC into install.env.
func writeBundleSpecLinux(opts Options, i installer, spec, label string) error {
	envFile := filepath.Join(opts.Home, "install.env")
	var lines []string
	if data, err := os.ReadFile(envFile); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "FLASHCLI_BUNDLE_PIP_SPEC=") {
				continue
			}
			lines = append(lines, line)
		}
	}
	// Do not accumulate blank lines across reinstalls.
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	lines = append(lines, "FLASHCLI_BUNDLE_PIP_SPEC="+spec)
	body := strings.Join(lines, "\n")
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if err := i.writeFile(envFile, []byte(body), 0o644, "bundle source"); err != nil {
		return err
	}
	i.printf("%s: %s\n", label, spec)
	return nil
}
