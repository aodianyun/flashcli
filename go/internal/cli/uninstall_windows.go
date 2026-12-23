//go:build windows

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func removeStandalonePath(root, exe string) error {
	bin := filepath.Join(root, "bin")
	if root == "" {
		bin = filepath.Dir(exe)
	}
	script := `$ErrorActionPreference='Stop'
$dir = $env:FLASHCLI_REMOVE_PATH
$p = [Environment]::GetEnvironmentVariable('Path','User')
if ($null -eq $p) { exit 0 }
$parts = $p -split ';'
$keep = @()
$removed = $false
foreach ($part in $parts) {
  if ($part.Trim().TrimEnd('\') -ieq $dir.Trim().TrimEnd('\')) { $removed = $true; continue }
  if ($part -ne '') { $keep += $part }
}
if (-not $removed) { exit 0 }
[Environment]::SetEnvironmentVariable('Path', ($keep -join ';'), 'User')`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "FLASHCLI_REMOVE_PATH="+bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("update user PATH: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func psSingleQuoted(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func removeStandaloneProgram(exe, root, home string, purge bool) error {
	if err := os.Remove(exe); err == nil || os.IsNotExist(err) {
		if purge {
			if root != "" && sameWindowsPath(root, home) {
				if err := removeStandaloneDataEntries(home); err != nil {
					return err
				}
			} else if home != "" {
				if err := os.RemoveAll(home); err != nil {
					return err
				}
			}
			if root != "" {
				_ = os.Remove(filepath.Join(root, "bin"))
				_ = os.Remove(root)
			}
		}
		return nil
	}
	// Windows locks the running executable. Rename it now, then let a detached
	// PowerShell helper finish deletion after this process exits.
	backup := exe + ".old"
	_ = os.Remove(backup)
	if err := os.Rename(exe, backup); err != nil {
		return fmt.Errorf("replace running executable: %w", err)
	}
	// Remove the marker/wheels now while the old process is exiting; the
	// detached helper below only handles locked executables and final dirs.
	lines := []string{
		"$ErrorActionPreference='SilentlyContinue'",
		"Start-Sleep -Seconds 2",
		"Remove-Item -LiteralPath " + psSingleQuoted(backup) + " -Force",
	}
	if purge {
		if root != "" && sameWindowsPath(root, home) {
			for _, name := range standaloneDataEntries {
				lines = append(lines, "Remove-Item -LiteralPath "+psSingleQuoted(filepath.Join(home, name))+" -Recurse -Force")
			}
			for _, name := range standaloneEnvFiles {
				lines = append(lines, "Remove-Item -LiteralPath "+psSingleQuoted(filepath.Join(home, name))+" -Force")
			}
		} else if home != "" {
			lines = append(lines, "Remove-Item -LiteralPath "+psSingleQuoted(home)+" -Recurse -Force")
		}
		if root != "" {
			lines = append(lines,
				"Remove-Item -LiteralPath "+psSingleQuoted(filepath.Join(root, "bin"))+" -Force",
				"Remove-Item -LiteralPath "+psSingleQuoted(root)+" -Force",
			)
		}
	} else {
		lines = append(lines,
			"Remove-Item -LiteralPath "+psSingleQuoted(filepath.Dir(exe))+" -Force",
			"Remove-Item -LiteralPath "+psSingleQuoted(filepath.Dir(filepath.Dir(exe)))+" -Force",
		)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", strings.Join(lines, "; "))
	if err := cmd.Start(); err != nil {
		_ = os.Rename(backup, exe)
		return fmt.Errorf("start self-removal helper: %w", err)
	}
	return nil
}

func sameWindowsPath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func validateStandalonePurgePaths(root, home string) error {
	if strings.TrimSpace(home) == "" || !filepath.IsAbs(home) {
		return fmt.Errorf("refusing purge with invalid data home %q", home)
	}
	clean := filepath.Clean(home)
	if sameWindowsPath(clean, string(filepath.Separator)) || strings.EqualFold(clean, filepath.VolumeName(clean)+`\`) {
		return fmt.Errorf("refusing to purge filesystem root %q", clean)
	}
	var protected []string
	for _, key := range []string{"USERPROFILE", "LOCALAPPDATA", "APPDATA", "ProgramFiles", "ProgramFiles(x86)", "ProgramData", "SystemRoot"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			protected = append(protected, filepath.Clean(value))
		}
	}
	for _, dir := range protected {
		if sameWindowsPath(clean, dir) {
			return fmt.Errorf("refusing to purge protected directory %q", clean)
		}
		if len(clean)+1 < len(dir) && strings.EqualFold(dir[:len(clean)+1], clean+string(filepath.Separator)) {
			return fmt.Errorf("refusing to purge %q because it contains protected directory %q", clean, dir)
		}
	}
	if root != "" && !filepath.IsAbs(root) {
		return fmt.Errorf("refusing purge with invalid install root %q", root)
	}
	return nil
}
