package version

import (
	"strconv"
	"strings"
)

// MinCompatible is the oldest runtime/Agent version a host may pair with. It
// can be overridden at build time with -ldflags.
var MinCompatible = "1.0.0"

// Compare compares two release versions. It returns -1 when a < b, 0 when they
// are equivalent, and 1 when a > b. A leading "v" and non-numeric suffixes are
// ignored, but the numeric segments stay significant (1.0.13.20261202 is newer
// than 1.0.13). Unparseable/empty versions are treated as "dev" and compare
// lower than any numeric release.
func Compare(a, b string) int {
	as := segments(a)
	bs := segments(b)
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// AtLeast reports whether got >= want. Empty/"dev" never satisfies a numeric
// minimum.
func AtLeast(got, want string) bool {
	if strings.TrimSpace(want) == "" {
		return true
	}
	if isDev(got) {
		return isDev(want)
	}
	return Compare(got, want) >= 0
}

func isDev(v string) bool {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	return v == "" || v == "dev" || v == "latest"
}

func segments(v string) []int {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if isDev(v) {
		return nil
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(leadingInt(part))
		if err != nil {
			// Stop at the first non-numeric segment (for example a build tag).
			break
		}
		out = append(out, n)
	}
	return out
}

func leadingInt(s string) string {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	return s[:end]
}
