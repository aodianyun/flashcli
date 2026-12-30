//go:build !windows

package device

import "github.com/aodianyun/flashcli/go/internal/paths"

// DefaultStorePath returns $FLASHCLI_HOME/flashserver/device-id on Linux and
// other non-Windows hosts.
func DefaultStorePath() string {
	return StorePathInHome(paths.Home())
}
