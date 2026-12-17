//go:build windows

package venv

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/runtime"
)

func testManifestWindows(t *testing.T) *manifest.Manifest {
	t.Helper()
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": float64(3), "protocol_version": float64(1),
		"name": "t", "python_abi": "310",
		"entry":   map[string]any{"run": map[string]any{"module": "run", "attr": "RunEngine"}},
		"runtime": map[string]any{"sm89-cu124-windows-x86_64-py310": "runtime/x"},
		"python_dependencies": map[string]any{
			"torch": map[string]any{"package": "torch", "index": "cu124"},
			"pip":   []any{"numpy"},
		},
	}
	m, err := manifest.LoadData(data, filepath.Join(t.TempDir(), "bundle"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestResolveBasePythonWindowsEnvValidation(t *testing.T) {
	t.Setenv("FLASHCLI_PYTHON_ROOT", t.TempDir())
	t.Setenv("FLASHCLI_PYTHON_ENV", filepath.Join(t.TempDir(), "noenv"))
	t.Setenv("FLASHCLI_PY310_BIN", filepath.Join(t.TempDir(), "missing python.exe"))
	if _, err := ResolveBasePython("310"); err == nil || !strings.Contains(err.Error(), "FLASHCLI_PY310_BIN") {
		t.Fatalf("expected FLASHCLI_PY310_BIN validation error, got %v", err)
	}
}

func TestEnsureSkipSetupWindows(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIMES_DIR", t.TempDir())
	m := testManifestWindows(t)
	if _, err := Ensure(context.Background(), "t-local-win", m, Options{SkipSetup: true}); err == nil {
		t.Fatal("expected missing venv python.exe error")
	}
}

func TestInstallPlanWindows(t *testing.T) {
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	m := testManifestWindows(t)
	plan := InstallPlan(`C:\venv\Scripts\python.exe`, m, "cu124", true)
	if len(plan) != 3 || !strings.Contains(strings.Join(plan[1], " "), "torch") {
		t.Fatalf("plan = %v", plan)
	}
	if got, err := runtime.VenvPython("missing"); err == nil || got != "" {
		t.Fatalf("VenvPython(missing) = %q, %v", got, err)
	}
}

func TestFingerprintStableWindows(t *testing.T) {
	m := testManifestWindows(t)
	if Fingerprint(m, "cu124") == "" || Fingerprint(m, "cu124") != Fingerprint(m, "cu124") {
		t.Fatal("fingerprint unstable")
	}
	_ = os.ErrNotExist
}
