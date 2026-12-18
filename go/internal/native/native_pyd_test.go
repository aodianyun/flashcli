package native

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const winEnv = "sm120-cu130-windows-x86_64-py312"

func TestParseFilenamePYD(t *testing.T) {
	name := "flash_rt_kernels-v1.2.0-" + winEnv + ".pyd"
	p, ok := ParseFilename(name, "")
	if !ok || p.ModuleBase != "flash_rt_kernels" || p.EnvKey != winEnv || p.PythonMinor != "312" {
		t.Fatalf("parsed = %+v, ok=%v", p, ok)
	}
}

func TestValidateRuntimeCellPYD(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "runtime", winEnv)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "flash_rt_kernels-v1.2.0-" + winEnv + ".pyd"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if errs := ValidateRuntimeCell(root, winEnv, dir); len(errs) != 0 {
		t.Fatalf("errors = %v", errs)
	}
	if got := DiscoverModuleBases(dir, winEnv); strings.Join(got, ",") != "flash_rt_kernels" {
		t.Fatalf("modules = %v", got)
	}
	if !HasNativeArtifacts(dir) {
		t.Fatal("HasNativeArtifacts should recognize .pyd")
	}
	if len(NativeSOPaths(dir, winEnv)) != 0 {
		t.Fatal("NativeSOPaths must remain ELF .so only for the Unix host-ABI gate")
	}
}

func TestValidateRuntimeMatrixRejectsSOInWindowsCell(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "runtime", winEnv)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "flash_rt_kernels-v1.2.0-" + winEnv + ".so"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	errs := ValidateRuntimeMatrixOptional(root, map[string]string{winEnv: "runtime/" + winEnv})
	if len(errs) == 0 {
		t.Fatal("expected Windows cell .so artifact to be rejected")
	}
	found := false
	for _, err := range errs {
		if strings.Contains(err, "requires .pyd native artifacts") && strings.Contains(err, name) {
			found = true
		}
	}
	if !found {
		t.Fatalf("errors = %v", errs)
	}
}

func TestValidateRuntimeMatrixRejectsPYDInLinuxCell(t *testing.T) {
	root := t.TempDir()
	env := "sm120-cu130-linux-x86_64-py312"
	dir := filepath.Join(root, "runtime", env)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "flash_rt_kernels-v1.2.0-" + env + ".pyd"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	errs := ValidateRuntimeMatrixOptional(root, map[string]string{env: "runtime/" + env})
	found := false
	for _, err := range errs {
		if strings.Contains(err, "requires .so native artifacts") && strings.Contains(err, name) {
			found = true
		}
	}
	if !found {
		t.Fatalf("errors = %v", errs)
	}
}

func TestProbeRuntimeABISkipsForeignExtension(t *testing.T) {
	root := t.TempDir()
	ext := ".pyd"
	if runtime.GOOS == "windows" {
		ext = ".so"
	}
	dir := filepath.Join(root, "runtime", winEnv)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "flash_rt_kernels-v1.2.0-" + winEnv + ext
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	called := false
	errs := ProbeRuntimeABI(root, map[string]string{winEnv: "runtime/" + winEnv}, func(string) (string, bool) {
		called = true
		return "", false
	})
	if len(errs) != 0 || called {
		t.Fatalf("foreign extension should be skipped: called=%v errs=%v", called, errs)
	}
}
