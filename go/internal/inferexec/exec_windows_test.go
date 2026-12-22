//go:build windows

package inferexec

import (
	"errors"
	"os"
	"testing"
)

func TestExecChildHelper(t *testing.T) {
	if os.Getenv("FLASHCLI_EXEC_HELPER") != "1" {
		return
	}
	os.Stdout.WriteString("child-stdout")
	if os.Getenv("FLASHCLI_EXEC_EXIT") == "7" {
		os.Exit(7)
	}
	os.Exit(0)
}

func TestExecRunsChildAndPropagatesExitCode(t *testing.T) {
	env := append(os.Environ(), "FLASHCLI_EXEC_HELPER=1", "FLASHCLI_EXEC_EXIT=7")
	err := Exec(os.Args[0], []string{os.Args[0], "-test.run=TestExecChildHelper"}, env)
	if err == nil {
		t.Fatal("expected non-zero child exit error")
	}
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("error = %v, want ExitError code 7", err)
	}
}

func TestExecSuccess(t *testing.T) {
	env := append(os.Environ(), "FLASHCLI_EXEC_HELPER=1", "FLASHCLI_EXEC_EXIT=0")
	if err := Exec(os.Args[0], []string{os.Args[0], "-test.run=TestExecChildHelper"}, env); err != nil {
		t.Fatalf("Exec success: %v", err)
	}
}
