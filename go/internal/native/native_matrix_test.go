package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const env = "sm89-cu124-linux-x86_64-py312"

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverModuleBases(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "flash_rt_kernels-v1.2.0-"+env+".so"))
	touch(t, filepath.Join(dir, "flash_rt_fa2-v1.2.0-"+env+".so"))
	touch(t, filepath.Join(dir, "random.so"))
	touch(t, filepath.Join(dir, "helper.cp312-win_amd64.pyd"))
	got := DiscoverModuleBases(dir)
	if strings.Join(got, ",") != "flash_rt_fa2,flash_rt_kernels" {
		t.Fatalf("modules = %v", got)
	}
}

func TestValidateRuntimeCellValid(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "runtime", env)
	touch(t, filepath.Join(dir, "flash_rt_kernels-v1.2.0-"+env+".so"))
	touch(t, filepath.Join(dir, "flash_rt_fa2-v1.2.0-"+env+".so"))
	if errs := ValidateRuntimeCell(root, env, dir); len(errs) != 0 {
		t.Fatalf("errors = %v", errs)
	}
}

func TestValidateRuntimeCellEmpty(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "runtime", env)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	errs := ValidateRuntimeCell(root, env, dir)
	if len(errs) == 0 || !strings.Contains(errs[0], "no native artifacts") {
		t.Fatalf("errors = %v", errs)
	}
}

func TestValidateRuntimeCellAllowsSharedBuildTag(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "runtime", env)
	touch(t, filepath.Join(dir, "flash_rt_kernels-v1.2.0-sm120-cu130-linux-x86_64-py312.so"))
	if errs := ValidateRuntimeCell(root, env, dir); len(errs) != 0 {
		t.Fatalf("errors = %v", errs)
	}
}

func TestValidateRuntimeMatrixMissingDir(t *testing.T) {
	root := t.TempDir()
	errs := ValidateRuntimeMatrix(root, map[string]string{env: "runtime/" + env})
	if len(errs) == 0 || !strings.Contains(errs[0], "missing") {
		t.Fatalf("errors = %v", errs)
	}
}

func TestValidateRuntimeMatrixSharedCell(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "runtime", "shared")
	touch(t, filepath.Join(shared, "flash_rt_kernels-v1.2.0-sm120-cu130-linux-x86_64-py312.so"))
	touch(t, filepath.Join(shared, "flash_rt_fa2-v1.2.0-sm120-cu130-linux-x86_64-py312.so"))
	rm := map[string]string{
		"env-a": "runtime/shared",
		"env-b": "runtime/shared/",
		"env-c": "",
	}
	if errs := ValidateRuntimeMatrix(root, rm); len(errs) != 0 {
		t.Fatalf("shared runtime errors = %v", errs)
	}
}

func TestValidateRuntimeMatrixSharedCellDeduplicatesErrors(t *testing.T) {
	root := t.TempDir()
	rm := map[string]string{
		"env-a": "runtime/missing",
		"env-b": "runtime/missing",
	}
	errs := ValidateRuntimeMatrix(root, rm)
	if len(errs) != 1 || !strings.Contains(errs[0], "missing runtime/missing") {
		t.Fatalf("shared missing cell errors = %v", errs)
	}
}
