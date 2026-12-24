package venv

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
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

func TestLineWriterReportsAggregateProgressMilestones(t *testing.T) {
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
	write("nvidia-cudnn-cu13 100.00 MiB/620.82 MiB")                            // first aggregate frame emits
	write("nvidia-cudnn-cu13 104.51 MiB/620.82 MiB")                            // <10% later: suppressed
	write("nvidia-cudnn-cu13 118.19 MiB/620.82 MiB")                            // still suppressed
	write("nvidia-cudnn-cu13 200.00 MiB/620.82 MiB")                            // +10% milestone emits
	write("nvidia-cudnn-cu13 280.00 MiB/620.82 MiB")                            // next milestone emits
	write("nvidia-cudnn-cu13 280.00 MiB/620.82 MiB torch 50.00 MiB/700.00 MiB") // active new package lowers overall %, emits once
	w.Flush()
	if len(updates) != 4 {
		t.Fatalf("updates = %v", updates)
	}
	if !strings.Contains(updates[0], "16%") || !strings.Contains(updates[1], "32%") ||
		!strings.Contains(updates[2], "45%") || !strings.Contains(updates[3], "25%") {
		t.Fatalf("milestone updates = %v", updates)
	}
	for _, update := range updates {
		if !strings.HasPrefix(update, "Preparing packages...") || strings.Contains(update, "nvidia-cudnn-cu13") || strings.Contains(update, "torch") {
			t.Fatalf("raw uv package table leaked into update: %q", update)
		}
	}
}

func TestLineWriterAggregatesWideMultiPackageFrame(t *testing.T) {
	var updates []string
	ctx := progress.WithSink(context.Background(), func(u progress.Update) {
		updates = append(updates, u.Detail)
	})
	w := &lineWriter{ctx: ctx, tail: &tailWriter{}}
	// Representative uv 0.14 frame: many concurrent packages are redrawn as one
	// long table. Host output is one concise aggregate line, not that table.
	frame := "Preparing packages... (14/23) " +
		"nvidia-cudnn-cu13 ----- 100.00 MiB/200.00 MiB " +
		"torch ----- 200.00 MiB/800.00 MiB 100%"
	if _, err := w.Write([]byte(frame + "\r")); err != nil {
		t.Fatal(err)
	}
	w.Flush()
	if len(updates) != 1 {
		t.Fatalf("updates = %v", updates)
	}
	got := updates[0]
	for _, want := range []string{"Preparing packages... 14/23", "61%", "300.0 MiB/1000.0 MiB"} {
		if !strings.Contains(got, want) {
			t.Fatalf("aggregate %q missing %q", got, want)
		}
	}
	for _, raw := range []string{"nvidia-cudnn-cu13", "torch", "-----"} {
		if strings.Contains(got, raw) {
			t.Fatalf("aggregate leaked raw table token %q: %q", raw, got)
		}
	}
}

func TestLineWriterUpdatesForegroundProgressInPlace(t *testing.T) {
	var out strings.Builder
	w := &lineWriter{ctx: context.Background(), out: &out, live: true, tail: &tailWriter{}}
	for _, frame := range []string{
		"Preparing packages... (0/1) idna ----- 0 B/100.00 MiB\r",
		"Preparing packages... (0/1) idna ----- 25.00 MiB/100.00 MiB\r",
		"Preparing packages... (0/1) idna ----- 100.00 MiB/100.00 MiB\r",
		"Prepared 1 package in 1.0s\r",
	} {
		if _, err := w.Write([]byte(frame)); err != nil {
			t.Fatal(err)
		}
	}
	w.Flush()
	text := out.String()
	if !strings.Contains(text, "\r\x1b[KPreparing packages...") {
		t.Fatalf("foreground progress did not use in-place carriage return: %q", text)
	}
	if strings.Contains(text, "idna") || strings.Contains(text, "-----") {
		t.Fatalf("raw per-package table was printed instead of aggregate progress: %q", text)
	}
	if strings.Count(text, "Preparing packages...") > 3 {
		t.Fatalf("foreground progress flooded lines: %q", text)
	}
	if !strings.Contains(text, "100%") {
		t.Fatalf("final in-place progress did not reach 100%%: %q", text)
	}
}

type lockedOutput struct {
	mu sync.Mutex
	b  strings.Builder
}

func (o *lockedOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *lockedOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

func TestLineWriterHeartbeatUpdatesDuringQuietProgress(t *testing.T) {
	oldInterval := progressHeartbeatInterval
	progressHeartbeatInterval = 10 * time.Millisecond
	defer func() { progressHeartbeatInterval = oldInterval }()

	out := &lockedOutput{}
	w := &lineWriter{ctx: context.Background(), out: out, live: true, tail: &tailWriter{}}
	if _, err := w.Write([]byte("Preparing packages... (0/2) alpha ----- 100.00 KiB/100.00 KiB\r")); err != nil {
		t.Fatal(err)
	}
	// Make elapsed visible immediately without waiting a real second.
	w.mu.Lock()
	w.packageStartedAt = time.Now().Add(-65 * time.Second)
	w.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for {
		text := out.String()
		if strings.Contains(text, "KiB · 65s") || strings.Contains(text, "KiB · 66s") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no heartbeat painted during quiet uv output: %q", text)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if strings.Contains(out.String(), "alpha") {
		t.Fatalf("heartbeat echoed raw uv package table: %q", out.String())
	}
	w.Flush()
	afterFlush := out.String()
	time.Sleep(30 * time.Millisecond)
	if got := out.String(); got != afterFlush {
		t.Fatalf("heartbeat kept writing after Flush: before=%q after=%q", afterFlush, got)
	}
}

func TestMultiPackageProgressDoesNotFinishBeforePrepared(t *testing.T) {
	var updates []string
	ctx := progress.WithSink(context.Background(), func(u progress.Update) {
		updates = append(updates, u.Detail)
	})
	w := &lineWriter{ctx: ctx, tail: &tailWriter{}}
	for _, frame := range []string{
		"Preparing packages... (0/2) alpha ----- 100.00 KiB/100.00 KiB\r",
		"Preparing packages... (0/2) alpha ----- 100.00 KiB/100.00 KiB beta ----- 0 B/100.00 KiB\r",
		"Prepared 2 packages in 1.0s\r",
	} {
		if _, err := w.Write([]byte(frame)); err != nil {
			t.Fatal(err)
		}
	}
	w.Flush()
	if !strings.Contains(updates[0], "0/2") || !strings.Contains(updates[0], "· 0%") || strings.Contains(updates[0], "100%") {
		t.Fatalf("partial byte aggregate claimed completion: %q", updates[0])
	}
	if !strings.Contains(updates[1], "2/2") || !strings.Contains(updates[1], "100%") {
		t.Fatalf("final summary = %q", updates[1])
	}
	if updates[len(updates)-1] != "Prepared 2 packages in 1.0s" {
		t.Fatalf("normal Prepared line lost: %v", updates)
	}
}

func TestLineWriterShortensUserHomePaths(t *testing.T) {
	home := paths.UserHome()
	if home == "" || home == "." || home == string(filepath.Separator) {
		t.Fatalf("test environment has no usable user home: %q", home)
	}
	var updates []string
	ctx := progress.WithSink(context.Background(), func(u progress.Update) {
		updates = append(updates, u.Detail)
	})
	w := &lineWriter{ctx: ctx, tail: &tailWriter{}}
	dir := filepath.Join(home, "runtimes", "demo", "venv")
	if _, err := w.Write([]byte("venv: creating " + dir + "\n")); err != nil {
		t.Fatal(err)
	}
	w.Flush()
	if len(updates) != 1 || !strings.HasPrefix(updates[0], "venv: creating ~") || strings.Contains(updates[0], home) {
		t.Fatalf("updates = %q, home = %q", updates, home)
	}
}

func TestLineWriterSplitsConPTYCursorFrames(t *testing.T) {
	var updates []string
	ctx := progress.WithSink(context.Background(), func(u progress.Update) {
		updates = append(updates, u.Detail)
	})
	w := &lineWriter{ctx: ctx, tail: &tailWriter{}}
	// ConPTY repaints the same progress rows using absolute cursor positions
	// rather than CR between frames. Both repaint boundaries must reach the
	// aggregate parser/throttler as separate frames.
	raw := "\x1b[3;1H⠸ Preparing packages... (0/2) idna ----- 16.00 KiB/69.34 KiB\x1b[4;240H" +
		"\x1b[3;1H⠹ Preparing packages... (1/2) idna ----- 52.00 KiB/69.34 KiB\x1b[?25h\x1b[4;240H"
	if _, err := w.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	w.Flush()
	all := strings.Join(updates, "\n")
	if !strings.Contains(all, "Preparing packages...") || !strings.Contains(all, "0/2 · 0%") || !strings.Contains(all, "1/2 · 50%") {
		t.Fatalf("cursor-position frames were not split/throttled: %v", updates)
	}
	if strings.ContainsAny(all, "\x1b[]⠸⠹") || strings.Contains(all, "-----") {
		t.Fatalf("terminal decoration leaked: %q", all)
	}
}

func TestCleanLineStripsOSCTitle(t *testing.T) {
	line := cleanLine("Using Python 3.12\x1b]0;C:\\Users\\demo\\uv.exe\x07 environment")
	if line != "Using Python 3.12 environment" {
		t.Fatalf("line = %q", line)
	}
}

func TestLineWriterDeduplicatesSpinnerFrames(t *testing.T) {
	var updates []string
	ctx := progress.WithSink(context.Background(), func(u progress.Update) {
		updates = append(updates, u.Detail)
	})
	w := &lineWriter{ctx: ctx, tail: &tailWriter{}}
	for _, spinner := range []string{"⠋", "⠹", "⠸", "⠴"} {
		if _, err := w.Write([]byte(spinner + " Resolving dependencies...\r")); err != nil {
			t.Fatal(err)
		}
	}
	w.Flush()
	if len(updates) != 1 || updates[0] != "Resolving dependencies..." {
		t.Fatalf("duplicate spinner frames leaked: %v", updates)
	}
}

func TestInstallerOutputCaptureIncludesForegroundRuns(t *testing.T) {
	cases := []struct {
		name    string
		stdio   bool
		hasSink bool
		want    bool
	}{
		{name: "foreground run", stdio: true, want: true},
		{name: "pull renderer", hasSink: true, want: true},
		{name: "desktop or server job", stdio: true, hasSink: true, want: true},
		{name: "quiet without job", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := installerOutputCaptured(tc.stdio, tc.hasSink); got != tc.want {
				t.Fatalf("installerOutputCaptured(%v, %v) = %v, want %v", tc.stdio, tc.hasSink, got, tc.want)
			}
		})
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
