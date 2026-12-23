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
			if err := os.RemoveAll(home); err != nil {
				return err
			}
			if root != "" && !sameWindowsPath(root, home) {
				return os.RemoveAll(root)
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
	lines := []string{
		"$ErrorActionPreference='SilentlyContinue'",
		"Start-Sleep -Seconds 2",
		"Remove-Item -LiteralPath " + psSingleQuoted(backup) + " -Force",
	}
	if purge {
		lines = append(lines, "Remove-Item -LiteralPath "+psSingleQuoted(home)+" -Recurse -Force")
		if root != "" && !sameWindowsPath(root, home) {
			lines = append(lines, "Remove-Item -LiteralPath "+psSingleQuoted(root)+" -Recurse -Force")
		}
	} else {
		lines = append(lines,
			"Remove-Item -LiteralPath "+psSingleQuoted(filepath.Dir(exe))+" -Force",
			"Remove-Item -LiteralPath "+psSingleQuoted(filepath.Dir(filepath.Dir(exe)))+" -Force",
		)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", strings.Join(lines, "; "))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start self-removal helper: %w", err)
	}
	return nil
}

func sameWindowsPath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
