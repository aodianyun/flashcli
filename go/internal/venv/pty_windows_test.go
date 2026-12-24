//go:build windows

package venv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/progress"
)

// TestConPtyCapturesTerminalProgress is a narrow Windows adapter acceptance:
// the child sees a console stderr (unlike an ordinary captured pipe) and the
// existing lineWriter turns its carriage-return progress into a percentage.
func TestConPtyCapturesTerminalProgress(t *testing.T) {
	if os.Getenv("FLASHCLI_TEST_CONPTY_CHILD") == "1" {
		if os.Getenv("FLASHCLI_TEST_CONPTY_MODE") == "slow" {
			time.Sleep(30 * time.Second)
			os.Exit(0)
		}
		if os.Getenv("FLASHCLI_TEST_CONPTY_MODE") == "fail" {
			fmt.Fprintln(os.Stderr, "simulated installer failure")
			os.Exit(7)
		}
		info, err := os.Stderr.Stat()
		terminal := err == nil && info.Mode()&os.ModeCharDevice != 0
		fmt.Fprintf(os.Stdout, "TTY=%t\n", terminal)
		fmt.Fprint(os.Stderr, "torch 100.00 MiB/200.00 MiB\r")
		os.Exit(0)
	}
	if !conptyAvailable() {
		t.Fatal("ConPTY is required on supported Windows hosts")
	}
	var updates []string
	ctx := progress.WithSink(context.Background(), func(u progress.Update) {
		updates = append(updates, u.Detail)
	})
	w := &lineWriter{ctx: ctx, tail: &tailWriter{}}
	env := append(os.Environ(), "FLASHCLI_TEST_CONPTY_CHILD=1")
	used, err := runInPseudoConsole(ctx, []string{os.Args[0], "-test.run=^TestConPtyCapturesTerminalProgress$"}, env, w)
	w.Flush()
	if !used {
		t.Fatal("Windows pseudo console was not used")
	}
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(updates, "\n")
	if !strings.Contains(all, "TTY=true") {
		t.Fatalf("child did not get a terminal stderr: %v", updates)
	}
	if !strings.Contains(all, "Preparing packages...") || !strings.Contains(all, "100.0 MiB/200.0 MiB") || !strings.Contains(all, "50%") {
		t.Fatalf("progress was not normalized: %v", updates)
	}
}

func TestConPtyReportsExitCodeAndCancelsChild(t *testing.T) {
	if !conptyAvailable() {
		t.Fatal("ConPTY is required on supported Windows hosts")
	}
	child := []string{os.Args[0], "-test.run=^TestConPtyCapturesTerminalProgress$"}
	failEnv := append(os.Environ(), "FLASHCLI_TEST_CONPTY_CHILD=1", "FLASHCLI_TEST_CONPTY_MODE=fail")
	var tail strings.Builder
	used, err := runInPseudoConsole(context.Background(), child, failEnv, &tail)
	if !used || err == nil {
		t.Fatalf("failing child: used=%v err=%v", used, err)
	}
	var coder interface{ ExitCode() int }
	if !errors.As(err, &coder) || coder.ExitCode() != 7 {
		t.Fatalf("exit error = %v, want exit code 7", err)
	}
	if !strings.Contains(tail.String(), "simulated installer failure") {
		t.Fatalf("child output was not captured: %q", tail.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	slowEnv := append(os.Environ(), "FLASHCLI_TEST_CONPTY_CHILD=1", "FLASHCLI_TEST_CONPTY_MODE=slow")
	time.AfterFunc(250*time.Millisecond, cancel)
	started := time.Now()
	used, err = runInPseudoConsole(ctx, child, slowEnv, io.Discard)
	if !used || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: used=%v err=%v", used, err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("cancel waited %s for a 30s child", elapsed)
	}
}

// TestForegroundStreamRunnerGetsProgressInsideRealTerminal reproduces the
// user-visible flashcli run path inside an outer ConPTY. The inner test process
// therefore has a real terminal stderr. Calling streamRunner with stdio=true
// and no sink must still give the uv-like grandchild its own pseudo console;
// testing runInPseudoConsole or lineWriter directly cannot catch a wrong
// capture decision in streamRunner.
func TestForegroundStreamRunnerGetsProgressInsideRealTerminal(t *testing.T) {
	const roleEnv = "FLASHCLI_TEST_FOREGROUND_ROLE"
	switch os.Getenv(roleEnv) {
	case "emitter":
		info, err := os.Stderr.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice == 0 {
			fmt.Fprintln(os.Stderr, "EMITTER_NO_TTY")
			os.Exit(9)
		}
		// Like uv: emit live progress only when stderr really is a terminal.
		fmt.Fprint(os.Stderr, "torch 100.00 MiB/200.00 MiB\r")
		// Stay quiet longer than the heartbeat interval, as uv can while
		// unpacking a large wheel. The foreground host must repaint the last
		// summary with elapsed seconds without receiving another uv frame.
		time.Sleep(1250 * time.Millisecond)
		fmt.Fprint(os.Stderr, "\rPrepared 1 package in 1.3s\r")
		os.Exit(0)
	case "inner":
		info, err := os.Stderr.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice == 0 {
			t.Fatal("inner foreground test did not receive the outer terminal")
		}
		env := withTestEnv(os.Environ(), roleEnv+"=emitter")
		err = (streamRunner{stdio: true}).Run(
			context.Background(),
			[]string{os.Args[0], "-test.run=^TestForegroundStreamRunnerGetsProgressInsideRealTerminal$"},
			env,
		)
		if err != nil {
			t.Fatalf("foreground streamRunner: %v", err)
		}
		return
	}
	if !conptyAvailable() {
		t.Fatal("ConPTY is required on supported Windows hosts")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var raw bytes.Buffer
	env := withTestEnv(os.Environ(), roleEnv+"=inner")
	used, err := runInPseudoConsole(
		ctx,
		[]string{os.Args[0], "-test.run=^TestForegroundStreamRunnerGetsProgressInsideRealTerminal$"},
		env,
		&raw,
	)
	if !used {
		t.Fatal("outer Windows pseudo console was not used")
	}
	if err != nil {
		t.Fatalf("outer foreground acceptance: %v\n%s", err, raw.String())
	}
	cleaned := oscRe.ReplaceAllString(raw.String(), "")
	cleaned = ansiRe.ReplaceAllString(cleaned, "")
	if !strings.Contains(cleaned, "Preparing packages...") || !strings.Contains(cleaned, "100.0 MiB/200.0 MiB") ||
		!strings.Contains(cleaned, "50%") {
		t.Fatalf("foreground streamRunner emitted no normalized progress; output:\n%s", cleaned)
	}
	if !regexp.MustCompile(` · [1-9][0-9]*s`).MatchString(cleaned) {
		t.Fatalf("foreground host did not repaint elapsed time during the quiet uv interval; output:\n%s", cleaned)
	}
}

// withTestEnv replaces an existing KEY= entry instead of appending a duplicate.
// Windows keeps both entries, and an inherited earlier value can win lookup,
// which would make this test recurse forever.
func withTestEnv(env []string, assignment string) []string {
	key, _, _ := strings.Cut(assignment, "=")
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return append(out, assignment)
}
