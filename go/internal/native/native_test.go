//go:build !windows

package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "py")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProbeRuntimeABI(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "runtime", env)
	touch(t, filepath.Join(dir, "flash_rt_kernels-dev-"+env+".so"))
	runtimeMap := map[string]string{env: "runtime/" + env}

	okPy := script(t, "exit 0\n")
	if errs := ProbeRuntimeABI(root, runtimeMap, func(string) (string, bool) { return okPy, true }); len(errs) != 0 {
		t.Fatalf("ok probe errors = %v", errs)
	}

	errs := ProbeRuntimeABI(root, runtimeMap, func(string) (string, bool) { return "", false })
	joined := strings.Join(errs, "\n")
	if !strings.Contains(joined, "no Python") {
		t.Fatalf("missing interpreter errors = %v", errs)
	}

	badPy := script(t, "echo 'Python version mismatch' 1>&2\nexit 2\n")
	errs = ProbeRuntimeABI(root, runtimeMap, func(string) (string, bool) { return badPy, true })
	if !strings.Contains(strings.Join(errs, "\n"), "does not match runtime environment") {
		t.Fatalf("abi mismatch errors = %v", errs)
	}
}

func TestProbeRuntimeABIProbesSharedCellOnce(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "runtime", "shared")
	touch(t, filepath.Join(shared, "flash_rt_kernels-dev-sm120-cu130-linux-x86_64-py312.so"))
	py := script(t, "exit 0\n")
	calls := 0
	rm := map[string]string{
		"sm120-cu130-linux-x86_64-py312": "runtime/shared",
		"sm89-cu130-linux-x86_64-py312":  "runtime/shared",
	}
	errs := ProbeRuntimeABI(root, rm, func(minor string) (string, bool) {
		calls++
		return py, true
	})
	if len(errs) != 0 {
		t.Fatalf("probe errors = %v", errs)
	}
	if calls != 1 {
		t.Fatalf("probe calls = %d, want 1 for shared runtime", calls)
	}
}
