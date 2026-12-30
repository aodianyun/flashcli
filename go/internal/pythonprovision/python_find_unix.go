//go:build !windows

package pythonprovision

// platformLauncherPython has no dedicated launcher on Unix; PATH candidates
// (python3, python) are checked by the shared resolver.
func platformLauncherPython() string { return "" }
