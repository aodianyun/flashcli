//go:build !windows

package setup

func installedWindowsFlavorsRegistry() (windowsFlavorState, error) {
	return windowsFlavorState{}, nil
}
