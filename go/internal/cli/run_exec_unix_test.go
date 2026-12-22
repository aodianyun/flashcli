//go:build !windows

package cli

import (
	"path/filepath"
	"testing"
)

func TestRunNativeExecLocal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_MODELS_DIR", filepath.Join(home, "models"))
	t.Setenv("FLASHCLI_SKIP_PREFLIGHT", "1")
	t.Setenv("FLASHCLI_SKIP_WEIGHTS", "1")
	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "sm89-cu124-linux-x86_64-py310")

	bundle := filepath.Join(home, "demo_exec")
	writeExecBundle(t, bundle)

	if code := Main([]string{"run", bundle, "--prompt", "hello"}); code != 0 {
		t.Fatalf("run exit = %d", code)
	}
}

func TestRunV4NativeExecLocal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_MODELS_DIR", filepath.Join(home, "models"))
	t.Setenv("FLASHCLI_SKIP_PREFLIGHT", "1")
	t.Setenv("FLASHCLI_SKIP_WEIGHTS", "1")
	t.Setenv("FLASHCLI_SKIP_VENV_SETUP", "1")
	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "sm89-cu124-linux-x86_64-py310")
	bundle := filepath.Join(home, "v4_exec")
	writeV4ExecBundle(t, bundle)
	if code := Main([]string{"run", bundle, "--prompt", "v4"}); code != 0 {
		t.Fatalf("v4 run exit = %d", code)
	}
}
