//go:build !windows

package venv

import (
	"context"
	"io"
	"os/exec"
)

// runInPseudoConsole runs a captured interactive installer through script(1).
// It reports false when the platform helper is unavailable so callers can keep
// the ordinary pipe path and installer functionality.
func runInPseudoConsole(ctx context.Context, argv, env []string, out io.Writer) (bool, error) {
	script, err := exec.LookPath("script")
	if err != nil {
		return false, nil
	}
	cmd := exec.CommandContext(ctx, script, "-qefc", shellJoin(argv), "/dev/null")
	cmd.Env = append(append([]string{}, env...), "TERM=xterm-256color")
	cmd.Stdout = out
	cmd.Stderr = out
	return true, cmd.Run()
}
