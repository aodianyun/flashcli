//go:build windows

package inferexec

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
)

// ExitError carries the child process exit code on Windows, where the host
// cannot replace itself with syscall.Exec.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("infer process exited with code %d", e.Code)
}

func (e *ExitError) Unwrap() error { return e.Err }

// ExitCode lets the CLI propagate the child's exit status.
func (e *ExitError) ExitCode() int { return e.Code }

// Exec runs the infer interpreter as a child process and returns its exit
// status. Windows has no syscall.Exec; keep stdio attached so interactive
// run/serve behavior matches the Unix re-exec path. Ctrl+C is delivered to the
// whole console group, so the parent stays alive until the child exits.
func Exec(python string, argv, env []string) error {
	if len(argv) == 0 {
		return errors.New("infer argv is empty")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	defer signal.Stop(ch)
	go func() {
		for range ch {
			// The child receives the console event too and owns shutdown.
		}
	}()

	err := cmd.Run()
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &ExitError{Code: exitErr.ExitCode(), Err: err}
	}
	return err
}
