package venv

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/progress"
)

func testManifest(t *testing.T) *manifest.Manifest {
	t.Helper()
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": float64(3), "protocol_version": float64(1),
		"name": "t", "python_abi": "310",
		"entry":   map[string]any{"run": map[string]any{"module": "run", "attr": "RunEngine"}},
		"runtime": map[string]any{"sm89-cu124-linux-x86_64-py310": "runtime/x"},
		"python_dependencies": map[string]any{
			"torch": map[string]any{"package": "torch", "index": "cu124"},
			"pip":   []any{"numpy", "safetensors"},
		},
	}
	m, err := manifest.LoadData(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestFingerprintStableAndSensitive(t *testing.T) {
	m := testManifest(t)
	a := Fingerprint(m, "cu124")
	if a != Fingerprint(m, "cu124") {
		t.Fatal("fingerprint not stable")
	}
	if a == Fingerprint(m, "cu128") {
		t.Fatal("fingerprint should change with torch index")
	}
}

func TestTorchIndexTorchDisabledKeepsLegacyFingerprint(t *testing.T) {
	t.Setenv("FLASHCLI_TORCH_INDEX", "")
	t.Setenv("FLASHCLI_CUDA_TAG", "124")
	m := testManifest(t)
	m.Raw["python_dependencies"] = map[string]any{"torch": false}
	if got := TorchIndex(m); got != "cu124" {
		t.Fatalf("torch:false index = %q, want legacy cu124", got)
	}
}

func TestParseTorchDependency(t *testing.T) {
	if pkg, idx := ParseTorchDependency(map[string]any{"package": "torch", "index": "auto"}); pkg != "torch" || idx != "auto" {
		t.Fatalf("dict -> %q %q", pkg, idx)
	}
	if pkg, _ := ParseTorchDependency(false); pkg != "" {
		t.Fatalf("false -> %q", pkg)
	}
	if pkg, _ := ParseTorchDependency("skip"); pkg != "" {
		t.Fatalf("skip -> %q", pkg)
	}
	if pkg, _ := ParseTorchDependency("torch>=2"); pkg != "torch>=2" {
		t.Fatalf("string -> %q", pkg)
	}
}

func TestInstallPlan(t *testing.T) {
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	m := testManifest(t)
	for _, python := range []string{"/v/bin/python", `C:\venv\Scripts\python.exe`} {
		t.Run(python, func(t *testing.T) {
			plan := InstallPlan(python, m, "cu124", true)
			if len(plan) != 3 {
				t.Fatalf("plan len = %d: %v", len(plan), plan)
			}
			joined := make([]string, len(plan))
			for i, argv := range plan {
				if len(argv) == 0 || argv[0] != python {
					t.Fatalf("plan[%d] does not start with interpreter %q: %v", i, python, argv)
				}
				joined[i] = strings.Join(argv, " ")
			}
			if !strings.Contains(joined[0], "flashcli-bundle[infer]") {
				t.Fatalf("first install should be infer: %s", joined[0])
			}
			if !strings.Contains(joined[1], "download.pytorch.org/whl/cu124") || !strings.Contains(joined[1], "torch") {
				t.Fatalf("torch install wrong: %s", joined[1])
			}
			if !strings.Contains(joined[2], "numpy") || !strings.Contains(joined[2], "safetensors") {
				t.Fatalf("pip deps wrong: %s", joined[2])
			}
		})
	}
}

func TestResolveBasePythonEnvValidation(t *testing.T) {
	t.Setenv("FLASHCLI_PYTHON_ROOT", t.TempDir())
	t.Setenv("FLASHCLI_PYTHON_ENV", filepath.Join(t.TempDir(), "noenv"))
	for _, name := range []string{"missing-python", "missing-python.exe"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FLASHCLI_PY310_BIN", filepath.Join(t.TempDir(), name))
			if _, err := ResolveBasePython("310"); err == nil || !strings.Contains(err.Error(), "FLASHCLI_PY310_BIN") {
				t.Fatalf("expected FLASHCLI_PY310_BIN validation error, got %v", err)
			}
		})
	}
}

func TestEnsureSkipSetup(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIMES_DIR", t.TempDir())
	m := testManifest(t)
	id := "t-local-xyz"
	if _, err := Ensure(context.Background(), id, m, Options{SkipSetup: true}); err == nil {
		t.Fatal("expected error when venv python missing")
	}
}

func TestLineWriterPercent(t *testing.T) {
	line := withPercent(cleanLine("\x1b[2Ktorch 123.4 MiB/732.8 MiB"))
	if !strings.Contains(line, "17%") {
		t.Fatalf("line = %q", line)
	}
	if strings.Contains(line, "\x1b") {
		t.Fatalf("ansi not stripped: %q", line)
	}
	if got := shellJoin([]string{"uv", "pip install", "a'b"}); got != `'uv' 'pip install' 'a'\''b'` {
		t.Fatalf("shellJoin = %q", got)
	}
}

func TestCleanProgressLine(t *testing.T) {
	line := withPercent(cleanLine("\x1b[2K? Preparing packages... (0/1) torch ------------------------------ 38.58 MiB/732.78 MiB"))
	if strings.Contains(line, "---") {
		t.Fatalf("bar not stripped: %q", line)
	}
	if !strings.Contains(line, "5%") || !strings.Contains(line, "torch") {
		t.Fatalf("line = %q", line)
	}
}

func TestLineWriterThrottlesProgressMilestones(t *testing.T) {
	var updates []string
	ctx := progress.WithSink(context.Background(), func(u progress.Update) {
		updates = append(updates, u.Detail)
	})
	w := &lineWriter{ctx: ctx, tail: &tailWriter{}}
	write := func(line string) {
		if _, err := w.Write([]byte(line + "\r")); err != nil {
			t.Fatal(err)
		}
	}
	write("nvidia-cudnn-cu13 100.00 MiB/620.82 MiB") // first line emits
	write("nvidia-cudnn-cu13 104.51 MiB/620.82 MiB") // same package, <10% later
	write("nvidia-cudnn-cu13 118.19 MiB/620.82 MiB") // still suppressed
	write("nvidia-cudnn-cu13 200.00 MiB/620.82 MiB") // +10% milestone emits
	write("torch 50.00 MiB/700.00 MiB")              // package change emits
	w.Flush()
	if len(updates) < 3 {
		t.Fatalf("updates = %v", updates)
	}
	if len(updates) > 4 {
		t.Fatalf("progress flooded updates: %v", updates)
	}
	if !strings.Contains(updates[0], "16%") || !strings.Contains(updates[1], "32%") || !strings.Contains(updates[2], "torch") {
		t.Fatalf("milestone updates = %v", updates)
	}
}

// A failed installer run must report the real cause (permission, missing
// wheel, network), not just "exit status 1".
func TestTailWriterKeepsLastLines(t *testing.T) {
	tw := &tailWriter{}
	for i := 0; i < 100; i++ {
		if _, err := fmt.Fprintf(tw, "line-%d\n", i); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = tw.Write([]byte("no newline tail"))
	tw.Flush()
	got := tw.String()
	if strings.Contains(got, "line-0\n") {
		t.Fatalf("tail kept too much: %q", got)
	}
	if !strings.Contains(got, fmt.Sprintf("line-%d", 99)) || !strings.HasSuffix(got, "no newline tail") {
		t.Fatalf("tail = %q", got)
	}
	if n := strings.Count(got, "\n") + 1; n != errTailLines {
		t.Fatalf("tail lines = %d, want %d: %q", n, errTailLines, got)
	}
}

func TestExecRunnerReportsOutputTail(t *testing.T) {
	if os.Getenv("FLASHCLI_TEST_FAIL_CMD") == "1" {
		fmt.Fprintln(os.Stderr, "error: could not create 'src/flashcli_bundle.egg-info': Permission denied")
		os.Exit(1)
	}
	t.Setenv("FLASHCLI_TEST_FAIL_CMD", "1")
	err := (ExecRunner{}).Run(context.Background(),
		[]string{os.Args[0], "-test.run=TestExecRunnerReportsOutputTail"}, os.Environ())
	if err == nil {
		t.Fatal("expected the helper command to fail")
	}
	if !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("error lacks the command output: %v", err)
	}
}

func TestCommandErrorIncludesTail(t *testing.T) {
	base := fmt.Errorf("exit status 1")
	tail := "error: could not create 'src/flashcli_bundle.egg-info': Permission denied"
	err := commandError([]string{"uv", "pip", "install"}, base, tail+"\n")
	msg := err.Error()
	if !strings.Contains(msg, "uv pip install") || !strings.Contains(msg, "Permission denied") {
		t.Fatalf("error = %q", msg)
	}
	if !errors.Is(err, base) {
		t.Fatalf("error does not wrap the exit status: %v", err)
	}
	if got := commandError([]string{"cmd"}, base, "   ").Error(); got != "cmd: exit status 1" {
		t.Fatalf("empty tail error = %q", got)
	}
}
