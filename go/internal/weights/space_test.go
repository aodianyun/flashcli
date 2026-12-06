package weights

import (
	"context"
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
	// A resumed single-stream download keeps its bytes in .incomplete; a
	// parallel one keeps them in .incomplete.partN.
	if err := os.WriteFile(filepath.Join(dir, "sub", "a.bin.incomplete"), make([]byte, 70), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{
		"b.bin.incomplete.part0":   20,
		"b.bin.incomplete.part1":   5,
		"c.bin.incomplete":         50,
		"d.bin.incomplete":         50,
		"d.bin.incomplete.part50":  50,
		"d.bin.incomplete.part100": 50,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := []remoteFile{
		{Path: "sub/a.bin", Size: 100}, // 70 on disk -> 30 missing
		{Path: "b.bin", Size: 30},      // 25 in parts -> 5 missing
		{Path: "c.bin", Size: 50},      // complete -> 0 missing
		{Path: "d.bin", Size: 200},     // 50 prefix + 100 parts -> 50 missing
		{Path: "skip.bin", Size: 0},
	}
	if got, want := missingBytes(dir, files), int64(30+5+50); got != want {
		t.Fatalf("missingBytes = %d, want %d", got, want)
	}
}

func TestHFDownloadChecksSpaceBeforeTransfer(t *testing.T) {
	old := diskFree
	diskFree = func(string) (int64, error) { return 1, nil }
	t.Cleanup(func() { diskFree = old })

	dest := t.TempDir()
	manifest := `{"repo":"x","revision":"r","files":[{"path":"model.bin","size":100}]}`
	if err := os.WriteFile(filepath.Join(dest, downloadManifestName), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	err := hfDownloadOnce(context.Background(), "http://127.0.0.1:1", Spec{Repo: "x"}, dest, nil, "r", true, false)
	if err == nil || !strings.Contains(err.Error(), "not enough disk space") {
		t.Fatalf("error = %v, want not enough disk space", err)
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
