//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"strings"
)

func removeStandalonePath(root, exe string) error {
	home, _ := os.UserHomeDir()
	for _, link := range []string{
		filepath.Join(home, ".local", "bin", "flashcli"),
		"/usr/local/bin/flashcli",
	} {
		if filepath.Clean(link) == filepath.Clean(exe) {
			continue
		}
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		resolved, err := filepath.EvalSymlinks(link)
		if err != nil || filepath.Clean(resolved) != filepath.Clean(exe) {
			continue
		}
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if home != "" {
		for _, rc := range []string{
			filepath.Join(home, ".profile"),
			filepath.Join(home, ".bashrc"),
			filepath.Join(home, ".zshrc"),
			filepath.Join(home, ".config", "fish", "config.fish"),
		} {
			removeManagedPathBlock(rc)
		}
	}
	return nil
}

// removeManagedPathBlock deletes only the marker-delimited snippet written by
// install.sh. All other shell configuration is preserved byte-for-byte.
func removeManagedPathBlock(path string) {
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "# >>> flashcli standalone PATH >>>") {
		return
	}
	lines := strings.Split(string(data), "\n")
	out := make([]string, 0, len(lines))
	inBlock := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "# >>> flashcli standalone PATH >>>" {
			inBlock = true
			continue
		}
		if inBlock {
			if strings.TrimSpace(line) == "# <<< flashcli standalone PATH <<<" {
				inBlock = false
			}
			continue
		}
		out = append(out, line)
	}
	_ = os.WriteFile(path, []byte(strings.Join(out, "\n")), 0o644)
}

func removeStandaloneProgram(exe, root, home string, purge bool) error {
	if err := os.Remove(exe); err != nil && !os.IsNotExist(err) {
		return err
	}
	exeDir := filepath.Dir(exe)
	removeEmptyDir(exeDir)
	if purge {
		if err := os.RemoveAll(home); err != nil {
			return err
		}
		if root != "" && filepath.Clean(root) != filepath.Clean(home) {
			if err := os.RemoveAll(root); err != nil {
				return err
			}
		}
		return nil
	}
	if root != "" {
		removeEmptyDir(filepath.Dir(exeDir))
		removeEmptyDir(root)
	}
	return nil
}
