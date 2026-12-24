//go:build windows

package paths

import "path/filepath"

func displayPathForms(home string) []string {
	native := home
	slash := filepath.ToSlash(home)
	if slash == native {
		return []string{native}
	}
	return []string{native, slash}
}

// Windows paths are case-insensitive. Logs and the home reported by Windows
// normally differ only in ASCII drive-letter case; avoid length-changing
// Unicode case folds because the scanner indexes the original bytes.
func equalDisplayFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func isDisplaySeparator(r rune) bool {
	return r == '\\' || r == '/'
}
