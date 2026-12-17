//go:build windows

package system

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompilerToolNamesWindows(t *testing.T) {
	c := strings.Join(compilerToolNames(CCompiler), ",")
	cxx := strings.Join(compilerToolNames(CXXCompiler), ",")
	if !strings.HasPrefix(c, "cl,") || !strings.Contains(c, "clang-cl") {
		t.Fatalf("c tools = %s", c)
	}
	if !strings.HasPrefix(cxx, "cl,") || !strings.Contains(cxx, "clang-cl") {
		t.Fatalf("cxx tools = %s", cxx)
	}
}

func TestCheckCompilersWindows(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cl.exe"), []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	statuses, err := Check(context.Background(), []string{"c-compiler", "cxx-compiler"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 2 || !statuses[0].Present || !statuses[1].Present {
		t.Fatalf("statuses = %+v", statuses)
	}
	if !strings.HasSuffix(strings.ToLower(statuses[0].Detail), "cl.exe") {
		t.Fatalf("detail = %q", statuses[0].Detail)
	}
}

func TestInstallFailsClosedWindows(t *testing.T) {
	err := Install(context.Background(), []Capability{CCompiler}, "312", true)
	if err == nil || !strings.Contains(err.Error(), "not supported on Windows") {
		t.Fatalf("Install error = %v", err)
	}
	hint := PackageHint(CCompiler, "312")
	if !strings.Contains(hint, "Build Tools") {
		t.Fatalf("hint = %q", hint)
	}
}
