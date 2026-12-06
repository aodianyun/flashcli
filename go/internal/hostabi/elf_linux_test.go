//go:build linux

package hostabi

import (
	"os"
	"path/filepath"
	"testing"
)

func TestELFVersionNeedsFromSystemLibc(t *testing.T) {
	path := findLib("libc.so.6")
	if path == "" {
		t.Fatal("libc.so.6 not found on this Linux host")
	}
	req, err := elfVersionNeeds(path)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if req.Glibc == "" {
		t.Fatalf("%s has no GLIBC version needs", path)
	}
	if !VersionAtLeast(req.Glibc, "2.2.5") {
		t.Fatalf("unexpected GLIBC requirement %q", req.Glibc)
	}
}

func TestRequirementsForUsesInProcessParser(t *testing.T) {
	path := findLib("libc.so.6")
	if path == "" {
		t.Fatal("libc.so.6 not found on this Linux host")
	}
	t.Setenv("PATH", t.TempDir()) // no readelf/objdump
	req := RequirementsFor([]string{path})
	if req.Glibc == "" {
		t.Fatal("parser should work without binutils on PATH")
	}
}

func TestELFVersionNeedsRejectsNonELF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-elf.so")
	if err := os.WriteFile(path, []byte("not an ELF file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := elfVersionNeeds(path); err == nil {
		t.Fatal("expected an error for a non-ELF file")
	}
}
