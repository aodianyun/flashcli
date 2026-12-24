//go:build windows

package venv

import "github.com/UserExistsError/conpty"

// Kept in a tiny helper so the contract test reads as behavior rather than a
// third-party symbol; the adapter itself checks the same capability.
func conptyAvailable() bool { return conpty.IsConPtyAvailable() }
