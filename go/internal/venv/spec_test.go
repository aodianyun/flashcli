package venv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadInstallEnvAppliesMirrorVars(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(home+"/install.env", []byte(
		"export FLASHCLI_INSTALL_REPO=https://example/x.git\n"+
			"export PIP_INDEX_URL=https://mirror/pypi/simple/\n"+
			"export HF_ENDPOINT=https://hf-mirror.example\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_HOME", home)
	for _, k := range []string{"PIP_INDEX_URL", "HF_ENDPOINT"} {
		old, had := os.LookupEnv(k)
		os.Unsetenv(k)
		defer func(key, val string, ok bool) {
			if ok {
				os.Setenv(key, val)
			} else {
				os.Unsetenv(key)
			}
		}(k, old, had)
	}
	LoadInstallEnv()
	if os.Getenv("PIP_INDEX_URL") != "https://mirror/pypi/simple/" {
		t.Fatalf("PIP_INDEX_URL = %q", os.Getenv("PIP_INDEX_URL"))
	}
	if os.Getenv("HF_ENDPOINT") != "https://hf-mirror.example" {
		t.Fatalf("HF_ENDPOINT = %q", os.Getenv("HF_ENDPOINT"))
	}
}

func TestFlashcliBundleSpecOverride(t *testing.T) {
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", "/tmp/bundle[infer]")
	spec, err := FlashcliBundleSpec()
	if err != nil || spec != "/tmp/bundle[infer]" {
		t.Fatalf("spec = %q, err = %v", spec, err)
	}
}

func TestFlashcliBundleSpecLocalDirGetsInferExtra(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/pyproject.toml", []byte(`[project]
name = "flashcli-bundle"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", dir)
	spec, err := FlashcliBundleSpec()
	if err != nil {
		t.Fatal(err)
	}
	if spec != dir+"[infer]" {
		t.Fatalf("spec = %q, want %q", spec, dir+"[infer]")
	}
	// An explicit spec is never rewritten.
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", dir+"[infer]")
	if spec, _ := FlashcliBundleSpec(); spec != dir+"[infer]" {
		t.Fatalf("spec = %q", spec)
	}
}

func TestFlashcliBundleSpecLocalDirWithSpaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dir with spaces", "flashcli-bundle")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\nname = \"flashcli-bundle\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", dir)
	spec, origin, err := FlashcliBundleSpecOrigin()
	if err != nil {
		t.Fatal(err)
	}
	if spec != dir+"[infer]" || origin == "" {
		t.Fatalf("spec=%q origin=%q", spec, origin)
	}
}

func TestFlashcliBundleSpecBundledWheelNextToExecutable(t *testing.T) {
	exeDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", "")
	t.Chdir(t.TempDir())
	oldExe, oldHome := osExecutable, homeDir
	t.Cleanup(func() { osExecutable, homeDir = oldExe, oldHome })
	osExecutable = func() (string, error) { return filepath.Join(exeDir, "flashcli.exe"), nil }
	homeDir = func() string { return home }
	wheel := filepath.Join(exeDir, "flashcli_bundle-0.3.4-py3-none-any.whl")
	if err := os.WriteFile(wheel, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec, origin, err := FlashcliBundleSpecOrigin()
	if err != nil {
		t.Fatal(err)
	}
	if spec != wheel+"[infer]" || !strings.Contains(origin, "bundled wheel") {
		t.Fatalf("spec=%q origin=%q", spec, origin)
	}
}

func TestFlashcliBundleSpecBundledWheelInHomeLib(t *testing.T) {
	exeDir := t.TempDir()
	home := t.TempDir()
	lib := filepath.Join(home, "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	wheel := filepath.Join(lib, "flashcli_bundle-0.3.4-py3-none-any.whl")
	if err := os.WriteFile(wheel, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", "")
	t.Chdir(t.TempDir())
	oldExe, oldHome := osExecutable, homeDir
	t.Cleanup(func() { osExecutable, homeDir = oldExe, oldHome })
	osExecutable = func() (string, error) { return filepath.Join(exeDir, "flashcli.exe"), nil }
	homeDir = func() string { return home }
	spec, _, err := FlashcliBundleSpecOrigin()
	if err != nil {
		t.Fatal(err)
	}
	if spec != wheel+"[infer]" {
		t.Fatalf("spec = %q, want %q", spec, wheel+"[infer]")
	}
}

func TestFlashcliBundleSpecGitDefault(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", "")
	t.Setenv("FLASHCLI_INSTALL_REPO", "")
	t.Setenv("FLASHCLI_INSTALL_REF", "")
	// Run from a dir with no local flashcli-bundle checkout.
	t.Chdir(t.TempDir())
	spec, err := FlashcliBundleSpec()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(spec, "git+https://github.com/aodianyun/flashcli.git@main") ||
		!strings.Contains(spec, "subdirectory=flashcli-bundle") {
		t.Fatalf("spec = %q", spec)
	}
}

func TestFlashcliBundleSpecInstallRepo(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_BUNDLE_PIP_SPEC", "")
	t.Setenv("FLASHCLI_INSTALL_REPO", "https://gitee.com/aodiansoft/flashcli.git")
	t.Setenv("FLASHCLI_INSTALL_REF", "v1.2.3")
	t.Chdir(t.TempDir())
	spec, err := FlashcliBundleSpec()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(spec, "gitee.com/aodiansoft/flashcli.git@v1.2.3") {
		t.Fatalf("spec = %q", spec)
	}
}
