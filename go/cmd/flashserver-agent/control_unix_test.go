//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteControlFileUnixMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.json")
	c := controlFile{Schema: 1, URL: "http://127.0.0.1:9999", Token: "secret", PID: os.Getpid()}
	if err := writeControlFile(path, c, 0o600, ""); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
}
