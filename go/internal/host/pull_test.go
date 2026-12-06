package host

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/progress"
)

func TestFormatPullUpdate(t *testing.T) {
	got := formatPullUpdate(progress.Update{
		Stage: "weights", Detail: "Qwen/Qwen3-1.7B",
		Written: 512 * 1024 * 1024, Total: 1024 * 1024 * 1024,
		FilesDone: 3, FilesTotal: 7, Percent: 50, SpeedBPS: 1.5 * 1024 * 1024,
	})
	for _, want := range []string{"Qwen/Qwen3-1.7B", "3/7 files", "50%", "1.5 MiB/s"} {
		if !strings.Contains(got, want) {
			t.Fatalf("formatPullUpdate = %q, missing %q", got, want)
		}
	}

	// A finished event reports the totals without a trailing rate.
	done := formatPullUpdate(progress.Update{
		Stage: "weights", Total: 1024, Percent: 100, Done: true, SpeedBPS: 1024,
	})
	if strings.Contains(done, "/s") {
		t.Fatalf("done update kept a rate: %q", done)
	}

	note := formatPullUpdate(progress.Update{Stage: "note", Detail: "venv: creating torch venv", Percent: -1})
	if note != "venv: creating torch venv" {
		t.Fatalf("note = %q", note)
	}
}

func TestRedactPullRefUsesTheModelID(t *testing.T) {
	err := fmt.Errorf(`sync bundle: No flashcli-bundle.json in FlashHub repo "http://hub/api/v1/repos/xym/gemma4_e2b_it:1.0.1"`)
	got := redactPullRef(err, "xym/gemma4_e2b_it:1.0.1", "google/gemma-4-E2B-it:1.0.1")
	if strings.Contains(got.Error(), "xym/gemma4_e2b_it:1.0.1") {
		t.Fatalf("ref not redacted: %v", got)
	}
	if !strings.Contains(got.Error(), "google/gemma-4-E2B-it:1.0.1") {
		t.Fatalf("model id missing: %v", got)
	}
	// Local paths and callers without a model id keep the original error.
	if redactPullRef(err, "bundles/x", "") != err {
		t.Fatal("an empty model id changed the error")
	}
}

func TestRedactPullRefKeepsTheErrorChain(t *testing.T) {
	base := fmt.Errorf("download %s: %w", "xym/gemma4_e2b_it:1.0.1", context.Canceled)
	got := redactPullRef(base, "xym/gemma4_e2b_it:1.0.1", "google/gemma-4-E2B-it:1.0.1")
	if !errors.Is(got, context.Canceled) {
		t.Fatalf("redacted error lost the cause: %v", got)
	}
	if strings.Contains(got.Error(), "xym/gemma4_e2b_it:1.0.1") {
		t.Fatalf("ref not redacted: %v", got)
	}
}
