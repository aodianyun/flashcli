//go:build unix

package m314dl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProvisionFromMirror(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_M314DL_SHA256", "")
	script := []byte("#!/bin/sh\necho 'm314dl 0.3.19'\n")
	archive := tarGz(t, "m314dl", script, 0o755)
	sum := sha256.Sum256(archive)
	asset, err := assetName("0.0.9")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + asset:
			_, _ = w.Write(archive)
		case "/checksums.txt":
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), asset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_M314DL_BASE", srv.URL)

	bin, err := Provision(context.Background(), "0.0.9", true)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(os.Getenv("FLASHCLI_HOME"), "tools", "m314dl", "0.0.9", "m314dl")
	if bin != want {
		t.Fatalf("bin = %s, want %s", bin, want)
	}
	v, err := Version(context.Background(), bin)
	if err != nil {
		t.Fatal(err)
	}
	if v != "0.3.19" {
		t.Fatalf("version = %q", v)
	}
}

func TestProvisionRejectsBadChecksum(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	archive := tarGz(t, "m314dl", []byte("#!/bin/sh\necho 'm314dl 0.3.19'\n"), 0o755)
	asset, err := assetName("0.0.9")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + asset:
			_, _ = w.Write(archive)
		case "/checksums.txt":
			fmt.Fprintf(w, "%064d  %s\n", 0, asset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_M314DL_BASE", srv.URL)
	_, err = Provision(context.Background(), "0.0.9", true)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
}

func TestEnsurePrefersExplicitBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "m314dl")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'm314dl 0.3.19'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_M314DL_BIN", bin)
	got, err := Ensure(context.Background(), true, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != bin {
		t.Fatalf("Ensure = %s, want %s", got, bin)
	}
}
