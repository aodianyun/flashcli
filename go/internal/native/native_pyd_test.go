package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const winEnv = "sm120-cu130-windows-x86_64-py312"

func TestLogicalModuleNameIgnoresBuildAndAbiTags(t *testing.T) {
	cases := map[string]string{
		"flash_rt_kernels-v1.2.0-" + winEnv + ".pyd":            "flash_rt_kernels",
		"flash_rt_kernels.cp312-win_amd64.pyd":                  "flash_rt_kernels",
		"flash_rt_fa2.cpython-312-x86_64-linux-gnu.so":          "flash_rt_fa2",
		"flash_rt_fa2-a3bd539-sm89-cu130-linux-x86_64-py312.so": "flash_rt_fa2",
		"random.pyd":           "random",
		"helper.custom-tag.so": "helper",
	}
	for name, want := range cases {
		if got := LogicalModuleName(name); got != want {
			t.Errorf("LogicalModuleName(%q) = %q, want %q", name, got, want)
		}
	}
	if got := LogicalModuleName(".hidden.pyd"); got != "" {
		t.Errorf("hidden extension should have no module name, got %q", got)
	}
}

func TestValidateRuntimeCellDirectoryDriven(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "runtime", winEnv)
	touch(t, filepath.Join(dir, "flash_rt_fa2.cp312-win_amd64.pyd"))
	touch(t, filepath.Join(dir, "flash_rt_omnivoice.cp312-win_amd64.pyd"))
	touch(t, filepath.Join(dir, "flash_rt_custom.cp311-win_amd64.pyd"))
	touch(t, filepath.Join(dir, "flash_rt_plain.pyd"))
	if errs := ValidateRuntimeCell(root, winEnv, dir); len(errs) != 0 {
		t.Fatalf("errors = %v", errs)
	}
	want := "flash_rt_custom,flash_rt_fa2,flash_rt_omnivoice,flash_rt_plain"
	if got := DiscoverModuleBases(dir); strings.Join(got, ",") != want {
		t.Fatalf("modules = %v, want %s", got, want)
	}
	if strings.Join(DiscoverModuleBases(dir), ",") != want {
		t.Fatalf("discovery must not depend on an env argument")
	}
	if !HasNativeArtifacts(dir) {
		t.Fatal("HasNativeArtifacts should recognize .pyd")
	}
	if len(NativeSOPaths(dir)) != 0 {
		t.Fatal("NativeSOPaths must remain ELF .so only for the Unix host-ABI gate")
	}
}

func TestValidateRuntimeCellRejectsNonFlashRtExtension(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "runtime", winEnv)
	touch(t, filepath.Join(dir, "flash_rt_kernels.cp312-win_amd64.pyd"))
	touch(t, filepath.Join(dir, "random.pyd"))
	if errs := ValidateRuntimeCell(root, winEnv, dir); len(errs) == 0 || !strings.Contains(strings.Join(errs, "\n"), "must start with flash_rt") {
		t.Fatalf("non-flash_rt extension should fail validation: %v", errs)
	}
	if got := DiscoverModuleBases(dir); strings.Join(got, ",") != "flash_rt_kernels" {
		t.Fatalf("only flash_rt extensions are runtime modules, got %v", got)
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
	if got := DiscoverModuleBases(dir); strings.Join(got, ",") != "flash_rt_kernels" {
		t.Fatalf("modules = %v", got)
	}
	if !HasNativeArtifacts(dir) {
		t.Fatal("HasNativeArtifacts should recognize .pyd")
	}
	if len(NativeSOPaths(dir)) != 0 {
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
	for _, tc := range []struct {
		name string
		goos string
		ext  string
	}{
		{"linux ignores pyd", "linux", ".pyd"},
		{"windows ignores so", "windows", ".so"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "runtime", winEnv)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			name := "flash_rt_kernels-v1.2.0-" + winEnv + tc.ext
			if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			called := false
			errs := probeRuntimeABI(root, map[string]string{winEnv: "runtime/" + winEnv}, func(string) (string, bool) {
				called = true
				return "", false
			}, tc.goos)
			if len(errs) != 0 || called {
				t.Fatalf("foreign extension should be skipped: called=%v errs=%v", called, errs)
			}
		})
	}
}
