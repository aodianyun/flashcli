// Package controlfile defines the shared file mode rules for the Agent control
// endpoint file. Both the Agent (writer/validator) and setup (systemd unit)
// must agree, otherwise setup installs a unit that the Agent rejects at start.
package controlfile

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// DefaultMode keeps the endpoint file readable to the owning group (the
// packaged install uses the flashcli group); it is never world-readable.
const DefaultMode = os.FileMode(0o640)

// ParseMode accepts an octal mode and only allows the documented values.
func ParseMode(raw string) (os.FileMode, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultMode, nil
	}
	n, err := strconv.ParseUint(raw, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid --control-file-mode %q: use an octal mode", raw)
	}
	mode := os.FileMode(n)
	switch mode {
	case 0o600, 0o640, 0o644:
		return mode, nil
	default:
		return 0, fmt.Errorf("unsupported --control-file-mode %s; use 0600, 0640, or 0644", raw)
	}
}
