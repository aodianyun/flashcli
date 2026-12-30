//go:build !linux

package setup

import (
	"context"
	"fmt"
	"io"
)

func installLinux(context.Context, Env, Options, io.Writer) error {
	return fmt.Errorf("native installation is only supported on Linux")
}

func resetLinuxDeviceID(context.Context, Env, Options, io.Writer) error {
	return fmt.Errorf("native device identity reset is only supported on Linux")
}
