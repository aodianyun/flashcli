package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// resetDeviceID explicitly rotates the persistent identity. It never runs on
// normal install/upgrade paths.
func resetDeviceID(ctx context.Context, env Env, opts Options, out io.Writer) error {
	if strings.TrimSpace(os.Getenv("FLASHCLI_DEVICE_ID")) != "" {
		return errors.New("cannot reset device id while FLASHCLI_DEVICE_ID is set")
	}
	backend := EffectiveBackend(env, opts.Backend)
	if env.OS == "windows" {
		// With the default auto backend, reset the installed flavor instead of
		// assuming native, so Windows-managed WSL updates its injected unit env.
		if strings.TrimSpace(opts.Backend) == "" || strings.EqualFold(strings.TrimSpace(opts.Backend), "auto") {
			if state, err := readInstalledWindowsFlavors(); err == nil && state.WSL && !state.Native {
				backend = "wsl"
			}
		}
		if backend == "wsl" {
			opts = resolveDistro(ctx, env, opts)
			return resetWSLDeviceID(ctx, env, opts, out)
		}
		return resetNativeWindowsDeviceID(ctx, env, opts, out)
	}
	if env.OS == "linux" {
		return resetLinuxDeviceID(ctx, env, opts, out)
	}
	return fmt.Errorf("device identity reset is not supported on %s", env.OS)
}

func removeAliasCacheFile(home string) {
	home = strings.TrimSpace(home)
	if home == "" {
		return
	}
	_ = os.Remove(filepath.Join(home, "flashserver", "model-aliases.json"))
}
