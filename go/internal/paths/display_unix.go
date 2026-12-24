//go:build !windows

package paths

func displayPathForms(home string) []string {
	return []string{home}
}

func equalDisplayFold(a, b string) bool {
	return a == b
}

func isDisplaySeparator(r rune) bool {
	return r == '/'
}
