package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompilerToolNamesForExplicitPlatform(t *testing.T) {
	cases := []struct {
		goos string
		cap  Capability
		want []string
	}{
		{"windows", CCompiler, []string{"cl", "clang-cl"}},
		{"windows", CXXCompiler, []string{"cl", "clang-cl"}},
		{"linux", CCompiler, []string{"cc", "gcc", "clang"}},
		{"linux", CXXCompiler, []string{"c++", "g++", "clang++"}},
	}
	for _, tc := range cases {
		got := strings.Join(compilerToolNamesFor(tc.cap, tc.goos), ",")
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s %s tools = %q, missing %s", tc.goos, tc.cap, got, want)
			}
		}
	}
}

func TestCheckCompilersWithInjectedPlatform(t *testing.T) {
	for _, tc := range []struct {
		goos, presentTool, detailSuffix string
	}{
		{"windows", "cl.exe", "cl.exe"},
		{"linux", "cc", "cc"},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			lookPath := func(name string) (string, error) {
				if tc.goos == "windows" && name == "cl" {
					return "/tools/" + tc.presentTool, nil
				}
				if tc.goos == "linux" && (name == "cc" || name == "g++") {
					return "/tools/" + name, nil
				}
				return "", errors.New("not found")
			}
			statuses, err := checkFor(context.Background(), []string{"c-compiler", "cxx-compiler"}, "", tc.goos, lookPath)
			if err != nil {
				t.Fatal(err)
			}
			if len(statuses) != 2 || !statuses[0].Present || !statuses[1].Present {
				t.Fatalf("statuses = %+v", statuses)
			}
			if !strings.HasSuffix(strings.ToLower(statuses[0].Detail), strings.ToLower(tc.detailSuffix)) {
				t.Fatalf("detail = %q", statuses[0].Detail)
			}
		})
	}
}

func TestCheckPythonHeadersFromExplicitOutput(t *testing.T) {
	include := filepath.Join(t.TempDir(), "include")
	if err := os.MkdirAll(include, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(include, "Python.h"), []byte("/* header */"), 0o644); err != nil {
		t.Fatal(err)
	}
	output := func(context.Context, string) ([]byte, error) {
		return []byte(`{"include":"` + filepath.ToSlash(include) + `","platinclude":""}`), nil
	}
	ok, detail := checkPythonHeadersWith(context.Background(), "python", output)
	if !ok || !strings.HasSuffix(filepath.ToSlash(detail), "/Python.h") {
		t.Fatalf("headers = %v, %q", ok, detail)
	}
}

func TestCheckPythonHeadersNotReady(t *testing.T) {
	statuses, err := Check(context.Background(), []string{"python-headers"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || statuses[0].Checked || statuses[0].Present {
		t.Fatalf("status = %+v", statuses)
	}
}

func TestInstallFailsClosedForWindowsFacts(t *testing.T) {
	err := installPlatformError("windows")
	if err == nil || !strings.Contains(err.Error(), "not supported on Windows") {
		t.Fatalf("Install error = %v", err)
	}
	if err := installPlatformError("linux"); err != nil {
		t.Fatalf("linux install gate = %v", err)
	}
	if hint := packageHintFor(CCompiler, "312", "windows"); !strings.Contains(hint, "Build Tools") {
		t.Fatalf("hint = %q", hint)
	}
}
