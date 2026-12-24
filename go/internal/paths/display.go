package paths

import (
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// UserHome returns the operating system user home used for display
// abbreviation. FlashCLI data can live outside it via FLASHCLI_HOME.
func UserHome() string {
	return userHome()
}

// Display formats a path for human-facing output. Absolute paths below the
// user's home use ~; internal paths, JSON values, and file operations keep the
// original form. The full value can be recovered with `flashcli doctor --json`.
func Display(path string) string {
	return ShortenText(path)
}

// ShortenText abbreviates complete user-home path prefixes inside human-facing
// text. It never rewrites URLs or paths outside the user home.
func ShortenText(text string) string {
	if text == "" {
		return text
	}
	home := filepath.Clean(userHome())
	if home == "" || home == "." || home == string(filepath.Separator) {
		return text
	}
	return shortenTextWithHome(text, home)
}

func shortenTextWithHome(text, home string) string {
	needles := displayHomeNeedles(home)
	if len(needles) == 0 {
		return text
	}
	var out strings.Builder
	changed := false
	for i := 0; i < len(text); {
		matched := ""
		for _, needle := range needles {
			if i+len(needle) <= len(text) && equalDisplayFold(text[i:i+len(needle)], needle) &&
				displayBoundaryBefore(text, i) && displayBoundaryAfter(text, i+len(needle)) {
				matched = needle
				break
			}
		}
		if matched != "" {
			out.WriteByte('~')
			i += len(matched)
			changed = true
			continue
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		if size < 1 {
			size = 1
		}
		out.WriteString(text[i : i+size])
		i += size
	}
	if !changed {
		return text
	}
	return out.String()
}

func displayHomeNeedles(home string) []string {
	clean := filepath.Clean(home)
	if clean == "" || clean == "." || clean == string(filepath.Separator) {
		return nil
	}
	needles := displayPathForms(clean)
	// Longest first keeps a forward-slash variant from splitting a longer
	// native-separator candidate at the same position.
	sort.SliceStable(needles, func(i, j int) bool { return len(needles[i]) > len(needles[j]) })
	return needles
}

func displayBoundaryBefore(text string, index int) bool {
	if index == 0 {
		return true
	}
	prev, _ := utf8.DecodeLastRuneInString(text[:index])
	if unicode.IsLetter(prev) || unicode.IsDigit(prev) {
		return false
	}
	switch prev {
	case '_', '-', '.', '/':
		return false
	}
	return !isDisplaySeparator(prev)
}

func displayBoundaryAfter(text string, index int) bool {
	if index >= len(text) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(text[index:])
	if isDisplaySeparator(next) {
		return true
	}
	if unicode.IsLetter(next) || unicode.IsDigit(next) {
		return false
	}
	switch next {
	case '_', '-', '.':
		return false
	}
	return true
}
