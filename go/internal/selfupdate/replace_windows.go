//go:build windows

package selfupdate

import "os"

func prepareReplacement(string) error { return nil }

func replaceFile(tmp, target string) error {
	// Fast path: the target is not running and can be replaced directly.
	if err := os.Rename(tmp, target); err == nil {
		return nil
	}
	// The running executable is locked against overwrite/delete, but Windows
	// allows renaming it. Move it aside, install the new binary, then remove
	// the backup once the old process exits (next launch via CleanupOld).
	backup := target + ".old"
	_ = os.Remove(backup)
	if err := os.Rename(target, backup); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Rename(backup, target)
		return err
	}
	_ = os.Remove(backup)
	return nil
}

func cleanupOld(target string) {
	_ = os.Remove(target + ".old")
}
