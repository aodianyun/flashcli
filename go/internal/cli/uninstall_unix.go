//go:build !windows

package cli

import (
	"fmt"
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
		if home != "" {
			if root != "" && filepath.Clean(root) == filepath.Clean(home) {
				if err := removeStandaloneDataEntries(home); err != nil {
					return err
				}
			} else if err := os.RemoveAll(home); err != nil {
				return err
			}
		}
		if root != "" {
			if root == home || filepath.Clean(root) != filepath.Clean(home) {
				removeEmptyDir(filepath.Join(root, "bin"))
				removeEmptyDir(root)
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

func validateStandalonePurgePaths(root, home string) error {
	if strings.TrimSpace(home) == "" || !filepath.IsAbs(home) {
		return fmt.Errorf("refusing purge with invalid data home %q", home)
	}
	clean := filepath.Clean(home)
	forbidden := map[string]bool{
		"/": true, "/bin": true, "/boot": true, "/dev": true, "/etc": true,
		"/home": true, "/lib": true, "/lib64": true, "/opt": true, "/proc": true,
		"/root": true, "/run": true, "/sbin": true, "/srv": true, "/sys": true,
		"/tmp": true, "/usr": true, "/usr/bin": true, "/usr/lib": true,
		"/usr/local": true, "/usr/local/bin": true, "/usr/sbin": true,
		"/var": true, "/var/lib": true, "/var/tmp": true,
	}
	if forbidden[clean] {
		return fmt.Errorf("refusing to purge unsafe data home %q", clean)
	}
	if userHome, err := os.UserHomeDir(); err == nil {
		userHome = filepath.Clean(userHome)
		if clean == userHome {
			return fmt.Errorf("refusing to purge the user home directory %q", clean)
		}
		if strings.HasPrefix(userHome, clean+string(filepath.Separator)) {
			return fmt.Errorf("refusing to purge %q because it contains the user home directory", clean)
		}
	}
	if root != "" && !filepath.IsAbs(root) {
		return fmt.Errorf("refusing purge with invalid install root %q", root)
	}
	return nil
}
