package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeCacheFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeCacheFixture(t *testing.T, home string) (bundle, weights string) {
	t.Helper()
	for _, area := range []string{"cache", "python", "tools", "runtimes"} {
		writeCacheFile(t, filepath.Join(home, area, "marker.bin"))
	}
	bundle = filepath.Join(home, "bundles", "demo", "1.0.0", "flashcli-bundle.json")
	weights = filepath.Join(home, "models", "demo", "1.0.0", "weights.bin")
	writeCacheFile(t, bundle)
	writeCacheFile(t, weights)
	return bundle, weights
}

func TestCacheCleanDefaultSharedCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	bundle, weights := writeCacheFixture(t, home)

	if code := Main([]string{"cache", "clean", "--yes"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	for _, area := range []string{"cache", "python", "tools"} {
		if _, err := os.Stat(filepath.Join(home, area)); err == nil {
			t.Fatalf("shared cache area %s not removed", area)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "runtimes")); err != nil {
		t.Fatalf("default clean must keep runtimes: %v", err)
	}
	for _, p := range []string{bundle, weights} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("cache clean must not touch %s: %v", p, err)
		}
	}
}

func TestCacheCleanConfirmation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	cache := filepath.Join(home, "cache", "marker")
	writeCacheFile(t, cache)

	run := func(answer string) (string, error) {
		cmd := New()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetIn(strings.NewReader(answer))
		cmd.SetArgs([]string{"cache", "clean"})
		err := cmd.Execute()
		return out.String(), err
	}

	out, err := run("n\n")
	if err != nil {
		t.Fatalf("abort execute: %v", err)
	}
	if !strings.Contains(out, "Continue? [y/N]") {
		t.Fatalf("missing prompt:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, "cache")); err != nil {
		t.Fatal("declining confirmation must keep shared cache")
	}
	if _, err := run("y\n"); err != nil {
		t.Fatalf("confirm execute: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "cache")); err == nil {
		t.Fatal("confirming must remove shared cache")
	}
}

func TestCacheCleanYesSkipsPreDeleteSizing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	marker := filepath.Join(home, "cache", "marker.bin")
	writeCacheFile(t, marker)
	cmd := New()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"cache", "clean", "-y"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("cache clean -y: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "(1 B)") {
		t.Fatalf("-y must not walk targets to print sizes:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Will remove 1 path(s):") || !strings.Contains(out.String(), "Removed ") {
		t.Fatalf("missing cleanup path output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Removing... ") || !strings.Contains(out.String(), "(100%)") {
		t.Fatalf("missing file-count progress:\n%s", out.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("cache target still exists: %v", err)
	}
}

func TestCleanupProgressTTYUpdatesInPlace(t *testing.T) {
	var out bytes.Buffer
	printer := &cleanupProgressPrinter{out: &out, tty: true, lastPct: -1}
	printer.Update(0, 1000)
	printer.Update(100, 1000) // within the TTY throttle interval
	printer.lastAt = printer.lastAt.Add(-200 * time.Millisecond)
	printer.Update(500, 1000)
	printer.lastAt = printer.lastAt.Add(-200 * time.Millisecond)
	printer.Update(1000, 1000)
	printer.Finish()
	text := out.String()
	if strings.Count(text, "\r\x1b[K") < 3 || !strings.Contains(text, "Removing... 500/1000 (50%)") || !strings.Contains(text, "(100%)") {
		t.Fatalf("missing in-place cleanup progress: %q", text)
	}
	if strings.Count(text, "Removing... 100/1000") != 0 {
		t.Fatalf("throttled frame was printed: %q", text)
	}
}

func TestCleanupProgressNonTTYIsSparse(t *testing.T) {
	var out bytes.Buffer
	printer := &cleanupProgressPrinter{out: &out, lastPct: -1}
	for done := int64(0); done <= 1000; done++ {
		printer.Update(done, 1000)
	}
	printer.Finish()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) > 12 || len(lines) < 10 {
		t.Fatalf("non-TTY progress must be sparse 10%% milestones, got %d lines:\n%s", len(lines), out.String())
	}
	if lines[0] != "Removing... 0/1000 (0%)" || lines[len(lines)-1] != "Removing... 1000/1000 (100%)" {
		t.Fatalf("milestone boundaries = %q ... %q", lines[0], lines[len(lines)-1])
	}
}

func TestCacheCleanRejectsArgs(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	if code := Main([]string{"cache", "clean", "some-ref"}); code == 0 {
		t.Fatal("cache clean must reject a ref argument")
	}
}
