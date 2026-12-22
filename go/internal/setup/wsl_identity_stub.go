//go:build !windows

package setup

import "errors"

func currentAndInteractiveUserSIDs() (string, string, error) {
	return "", "", errors.New("the Windows setup user identity is only available on Windows")
}
