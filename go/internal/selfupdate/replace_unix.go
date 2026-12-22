//go:build !windows

package selfupdate

import "os"

func prepareReplacement(path string) error {
	return os.Chmod(path, 0o755)
}

func replaceFile(tmp, target string) error {
	return os.Rename(tmp, target)
}

func cleanupOld(string) {}
