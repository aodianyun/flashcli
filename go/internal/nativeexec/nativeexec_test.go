//go:build !windows

package nativeexec

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/manifest"
)

func fixtureRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", "..", "tests", "contract", "conformance", "fixtures", "exec_echo"))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestProcessStdioRoundTrip(t *testing.T) {
	root := fixtureRoot(t)
	entry := &manifest.EntrySpec{Kind: "native-exec", Native: map[string]any{"command": []any{"bin/exec_echo"}}}
	spec, err := SpecFromEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	ph := Placeholders{Checkpoint: "/tmp/ckpt", BundleRoot: root, ModelsDir: "/m", Preset: "exec_echo"}
	p, err := Start(context.Background(), spec, ph, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Close(context.Background())

	if got := p.Ready()["checkpoint"]; got != "/tmp/ckpt" {
		t.Fatalf("ready checkpoint = %v", got)
	}
	out, err := p.Run(context.Background(), map[string]any{"prompt": "hello"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out["echo"] != "hello" {
		t.Fatalf("echo = %v", out["echo"])
	}
}

func TestEnsureExecutable(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "srv")
	if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureExecutable(f)
	fi, err := os.Stat(f)
	if err != nil || fi.Mode()&0o111 == 0 {
		t.Fatalf("exec bit not set: %v", err)
	}
	// missing path / dir: must be a no-op, not a panic
	ensureExecutable(filepath.Join(dir, "nope"))
	ensureExecutable(dir)
}
