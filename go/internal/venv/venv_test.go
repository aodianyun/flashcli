//go:build !windows

package venv

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/progress"
	"github.com/aodianyun/flashcli/go/internal/runtime"
)

type failRunner struct{ t *testing.T }

func (f failRunner) Run(context.Context, []string, []string) error {
	f.t.Fatal("runner should not be called")
	return nil
}

func TestEnsureReusesMatchingVenv(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIMES_DIR", t.TempDir())
	m := testManifest(t)
	id := "t-local-abc"
	venvDir := runtime.VenvDir(id)
	python := filepath.Join(venvDir, "bin", "python")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("#!/bin/sh\nif [ \"$1\" = \"-c\" ]; then echo 3.10; exit 0; fi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fp := Fingerprint(m, "cu124")
	if err := os.MkdirAll(runtime.Dir(id), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runtime.FingerprintPath(id), []byte(fp+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Ensure(context.Background(), id, m, Options{Runner: failRunner{t}, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if got != python {
		t.Fatalf("python = %q, want %q", got, python)
	}
}

func TestEnsureReportsInstallOrigin(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIMES_DIR", t.TempDir())
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", "")
	var buf bytes.Buffer
	progress.SetOutput(&buf)
	progress.SetQuiet(false)
	t.Cleanup(func() {
		progress.SetOutput(os.Stderr)
		progress.SetQuiet(false)
	})

	m := testManifest(t)
	_, _ = Ensure(context.Background(), "t-report-1", m, Options{BasePython: "/bin/false", Runner: okRunner{}})

	got := buf.String()
	if !strings.Contains(got, "flashcli-bundle[infer] from") {
		t.Fatalf("missing install-origin note: %q", got)
	}
	if !strings.Contains(got, "from ") || !strings.Contains(got, "torch") {
		t.Fatalf("missing torch source note: %q", got)
	}
}

type okRunner struct{}

func (okRunner) Run(context.Context, []string, []string) error { return nil }

func TestResolveBasePythonChecksABI(t *testing.T) {
	dir := t.TempDir()
	write := func(name, ver string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		script := "#!/bin/sh\nif [ \"$1\" = \"-c\" ]; then echo '" + ver + "'; exit 0; fi\nexit 1\n"
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("python3", "3.12")
	t.Setenv("PATH", dir)
	t.Setenv("FLASHCLI_PYTHON_ROOT", filepath.Join(dir, "pyroot"))
	t.Setenv("FLASHCLI_PYTHON_ENV", filepath.Join(dir, "noenv"))
	t.Setenv("FLASHCLI_PY310_BIN", "")
	t.Setenv("FLASHCLI_BASE_PYTHON", "")

	if got, err := ResolveBasePython("310"); err == nil {
		t.Fatalf("expected error for python3=3.12 with abi=310, got %q", got)
	}

	py310 := write("python3.10", "3.10")
	if got, err := ResolveBasePython("310"); err != nil || got != py310 {
		t.Fatalf("ResolveBasePython(310) = %q, %v; want %q", got, err, py310)
	}
}

func TestStreamRunnerPTYPercent(t *testing.T) {
	if _, err := exec.LookPath("script"); err != nil {
		t.Fatal("dev/pr profile requires util-linux `script`")
	}
	var updates []string
	ctx := progress.WithSink(context.Background(), func(u progress.Update) {
		updates = append(updates, u.Detail)
	})
	err := (streamRunner{}).Run(ctx, []string{"sh", "-c", `printf '\033[2Ktorch 123.4 MiB/732.8 MiB\r'`}, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range updates {
		if strings.Contains(u, "17%") {
			return
		}
	}
	t.Fatalf("no percent update: %v", updates)
}
