package setup

import "fmt"

// windowsFlavorState records the two mutually exclusive Windows delivery
// flavors found from their installed-product records.
type windowsFlavorState struct {
	Native bool
	WSL    bool
}

func isInstallOrRepair(opts Options) bool {
	if opts.Uninstall || opts.ResetWSLRecovery || opts.StopService || opts.StartService ||
		opts.EnableAutostart || opts.DisableAutostart {
		return false
	}
	return opts.Action == "" || opts.Action == "install" || opts.Action == "repair"
}

// validateWindowsFlavorChoice rejects a Windows install/repair that would mix
// the native and WSL flavors. Reinstalling or repairing the same flavor is
// allowed; switching requires uninstalling the other flavor first.
func validateWindowsFlavorChoice(state windowsFlavorState, backend string, opts Options) error {
	if !isInstallOrRepair(opts) {
		return nil
	}
	switch backend {
	case "native":
		if state.WSL {
			return fmt.Errorf("the native Windows and Windows + WSL FlashServer flavors are mutually exclusive: a Windows + WSL installation is present; uninstall it before installing or repairing the native Windows flavor")
		}
	case "wsl":
		if state.Native {
			return fmt.Errorf("the native Windows and Windows + WSL FlashServer flavors are mutually exclusive: a native Windows installation is present; uninstall it before installing or repairing the Windows + WSL flavor")
		}
	}
	return nil
}
