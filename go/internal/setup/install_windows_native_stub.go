//go:build !windows

package setup

import (
	"context"
	"fmt"
	"io"
)

func installWindowsNative(context.Context, Env, Options, io.Writer) error {
	return fmt.Errorf("native Windows installation is only supported on Windows")
}

func uninstallWindowsNative(context.Context, Env, Options, io.Writer) error {
	return fmt.Errorf("native Windows uninstall is only supported on Windows")
}
