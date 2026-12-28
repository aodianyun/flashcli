//go:build live

package venv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/uv"
)

// Live profile: creates a minimal venv (flashcli-bundle[infer] only) with the
// uv backend and checks reuse.
func TestUVVenvIntegration(t *testing.T) {
	base := ""
	for _, name := range []string{
		os.Getenv("FLASHCLI_PYTHON"),
		"python3.12",
		"python3",
		"python",
	} {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if p, err := exec.LookPath(name); err == nil {
			base = p
			break
		}
	}
	if base == "" {
		t.Fatal("live profile requires a Python 3 interpreter on PATH")
	}
	abiOut, err := exec.Command(base, "-c", "import sys; print(f'{sys.version_info[0]}{sys.version_info[1]:02d}')").Output()
	if err != nil {
		t.Fatalf("probe base Python ABI: %v", err)
	}
	abi := strings.TrimSpace(string(abiOut))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var uvBin string
	for attempt := 0; attempt < 3; attempt++ {
		uvBin, err = uv.Ensure(ctx, true, true)
		if err == nil {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
	if err != nil {
		t.Fatalf("resolve uv: %v", err)
	}
	t.Setenv("FLASHCLI_UV_BIN", uvBin)
	specDir, err := filepath.Abs(filepath.Join("..", "..", "..", "flashcli-bundle"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(specDir); err != nil {
		t.Fatalf("no local flashcli-bundle checkout: %v", err)
	}
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_VENV_BACKEND", "uv")
	t.Setenv("PIP_INDEX_URL", "https://mirrors.aliyun.com/pypi/simple/")
	t.Setenv("PIP_TRUSTED_HOST", "mirrors.aliyun.com")
	t.Setenv("UV_CACHE_DIR", filepath.Join(home, "cache", "uv"))
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", specDir+"[infer]")

	m := &manifest.Manifest{Name: "uvtest", Root: t.TempDir(), Raw: map[string]any{
		"python_abi":          abi,
		"python_dependencies": map[string]any{"pip": []any{}},
	}}
	py, err := Ensure(ctx, "uvtest-local", m, Options{Quiet: true, NoAutoInstall: true, BasePython: base})
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(py, "-c", "import flashcli_bundle;print('ok')").CombinedOutput()
	if err != nil {
		t.Fatalf("import flashcli_bundle failed: %s (%v)", out, err)
	}
	py2, err := Ensure(ctx, "uvtest-local", m, Options{Quiet: true, NoAutoInstall: true, BasePython: base})
	if err != nil {
		t.Fatal(err)
	}
	if py2 != py {
		t.Fatalf("second Ensure rebuilt the venv: %q != %q", py2, py)
	}
}
