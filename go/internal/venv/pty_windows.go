//go:build windows

package venv

import (
	"context"
	"fmt"
	"io"
	"strings"
	"syscall"
	"time"

	"github.com/UserExistsError/conpty"
)

// runInPseudoConsole runs a captured interactive installer on a Windows pseudo
// console. uv otherwise disables its byte/percentage progress when stderr is a
// pipe (the normal CLI pull and flashserver job path).
func runInPseudoConsole(ctx context.Context, argv, env []string, out io.Writer) (bool, error) {
	if len(argv) == 0 || !conpty.IsConPtyAvailable() {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	args := make([]string, len(argv))
	for i, arg := range argv {
		args[i] = syscall.EscapeArg(arg)
	}
	terminal, err := conpty.Start(
		strings.Join(args, " "),
		conpty.ConPtyEnv(setTerminalEnv(env)),
		conpty.ConPtyDimensions(240, 40),
	)
	if err != nil {
		// ConPTY is a progress enhancement. An unavailable or failed pseudo
		// console must not make a package install impossible.
		return false, nil
	}
	closed := false
	closeTerminal := func() {
		if !closed {
			closed = true
			_ = terminal.Close()
		}
	}
	defer closeTerminal()

	copyDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, terminal)
		close(copyDone)
	}()
	type waitResult struct {
		code uint32
		err  error
	}
	waited := make(chan waitResult, 1)
	go func() {
		code, err := terminal.Wait(context.Background())
		waited <- waitResult{code: code, err: err}
	}()

	select {
	case <-ctx.Done():
		closeTerminal()
		return true, ctx.Err()
	case result := <-waited:
		// uv has exited; give the pipe reader a brief chance to drain. ConPTY's
		// output handle is owned by the library and is closed together with the
		// pseudo console, so waiting indefinitely for EOF could deadlock.
		select {
		case <-copyDone:
		case <-time.After(100 * time.Millisecond):
		}
		closeTerminal()
		if result.err != nil {
			return true, result.err
		}
		if result.code != 0 {
			return true, &ptyExitError{code: result.code}
		}
		return true, nil
	}
}

type ptyExitError struct{ code uint32 }

func (e *ptyExitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }
func (e *ptyExitError) ExitCode() int { return int(e.code) }

func setTerminalEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "TERM") || strings.EqualFold(key, "COLORTERM") {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "TERM=xterm-256color", "COLORTERM=truecolor")
}
