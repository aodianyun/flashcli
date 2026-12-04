package weights

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMissingBytesCountsPartialFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "a.bin"), make([]byte, 40), 0o644); err != nil {
		t.Fatal(err)
	}
	files := []remoteFile{
		{Path: "sub/a.bin", Size: 100},
		{Path: "b.bin", Size: 30},
		{Path: "skip.bin", Size: 0},
	}
	if got, want := missingBytes(dir, files), int64(60+30); got != want {
		t.Fatalf("missingBytes = %d, want %d", got, want)
	}
}

func TestEnsureSpaceFailsEarlyWhenShort(t *testing.T) {
	dir := t.TempDir()
	// An impossible requirement must fail regardless of the real free space.
	err := ensureSpace(dir, 1<<62)
	if err == nil {
		t.Fatal("expected a space error")
	}
	msg := err.Error()
	for _, want := range []string{"not enough disk space", dir, "FLASHCLI_HOME"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %q, missing %q", msg, want)
		}
	}
	if err := ensureSpace(dir, 1); err != nil {
		t.Fatalf("small requirement failed: %v", err)
	}
	if err := ensureSpace(dir, 0); err != nil {
		t.Fatalf("zero requirement failed: %v", err)
	}
}

func TestHTTPStatusErrorHidesSignedQuery(t *testing.T) {
	err := httpStatusError("https://cdn.example/model.bin?token=secret", 404)
	msg := err.Error()
	if !strings.Contains(msg, "HTTP 404") || !strings.Contains(msg, "not found") {
		t.Fatalf("error = %q", msg)
	}
	if strings.Contains(msg, "secret") {
		t.Fatalf("signed query leaked: %q", msg)
	}
}
