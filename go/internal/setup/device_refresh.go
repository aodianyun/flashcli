package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/device"
)

// Device identity facts are variables only so tests can pin them without
// touching real hardware.
var (
	deviceHostFacts   = device.HostFacts
	deviceTargetFacts = device.HostFactsForTarget
)

const deviceIDRefreshMarker = "DEVICE_ID_REFRESH"

func printDeviceIDRefreshResult(out io.Writer, changed bool) {
	fmt.Fprintf(out, "%s changed=%t\n", deviceIDRefreshMarker, changed)
}

func previewDeviceIDRefresh(storePath string, facts device.Facts, out io.Writer) error {
	preview, err := device.PreviewRefreshIdentity(storePath, facts)
	if err != nil {
		return fmt.Errorf("preview device identity refresh: %w", err)
	}
	if preview.Changed {
		fmt.Fprintln(out, "Device ID would change after refresh.")
	} else {
		fmt.Fprintln(out, "Device ID is already current; refresh not needed.")
	}
	printDeviceIDRefreshResult(out, preview.Changed)
	return nil
}

// refreshDeviceID recomputes the persistent identity from the current
// environment. Preview mode never mutates the host; apply mode is a no-op when
// the derived id already matches the stored id, and otherwise replaces only the
// target identity store/unit and restarts only the target flashserver service.
func refreshDeviceID(ctx context.Context, env Env, opts Options, out io.Writer) error {
	if strings.TrimSpace(os.Getenv("FLASHCLI_DEVICE_ID")) != "" {
		return errors.New("cannot refresh device id while FLASHCLI_DEVICE_ID is set")
	}
	backend := EffectiveBackend(env, opts.Backend)
	if env.OS == "windows" {
		// With the default auto backend, refresh the installed flavor instead of
		// assuming native, so Windows-managed WSL updates its injected unit env.
		if strings.TrimSpace(opts.Backend) == "" || strings.EqualFold(strings.TrimSpace(opts.Backend), "auto") {
			if state, err := readInstalledWindowsFlavors(); err == nil && state.WSL && !state.Native {
				backend = "wsl"
			}
		}
		if backend == "wsl" {
			if !opts.PreviewDeviceID {
				opts = resolveDistro(ctx, env, opts)
			}
			return refreshWSLDeviceID(ctx, env, opts, out)
		}
		return refreshNativeWindowsDeviceID(ctx, env, opts, out)
	}
	if env.OS == "linux" {
		return refreshLinuxDeviceID(ctx, env, opts, out)
	}
	return fmt.Errorf("device identity refresh is not supported on %s", env.OS)
}

func removeAliasCacheFile(home string) {
	home = strings.TrimSpace(home)
	if home == "" {
		return
	}
	_ = os.Remove(filepath.Join(home, "flashserver", "model-aliases.json"))
}

func rollbackDeviceIdentity(ctx context.Context, storePath string, previous device.StoreRecord, existed bool) error {
	return device.RestoreIdentity(ctx, storePath, previous, existed)
}
