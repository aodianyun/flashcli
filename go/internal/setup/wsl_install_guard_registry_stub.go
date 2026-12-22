//go:build !windows

package setup

import "errors"

var errWSLMachineStateUnsupported = errors.New("machine-wide WSL recovery state is only available on Windows")

func readMachineWSLGuardRegistry() (wslInstallGuard, bool, error) {
	return wslInstallGuard{}, false, errWSLMachineStateUnsupported
}

func writeMachineWSLGuardRegistry(wslInstallGuard) error {
	return errWSLMachineStateUnsupported
}
