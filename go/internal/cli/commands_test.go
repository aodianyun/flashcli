package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionCmd(t *testing.T) {
	if code := Main([]string{"version"}); code != 0 {
		t.Fatalf("version exit = %d", code)
	}
}

func TestDoctorCmd(t *testing.T) {
	// 0 when every probe is satisfied, 1 when a probe is missing — never a crash.
	if code := Main([]string{"doctor"}); code != 0 && code != 1 {
		t.Fatalf("doctor exit = %d", code)
	}
}

func TestModelsEnvsLocal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	bundle := filepath.Join(home, "demo_exec")
	writeExecBundle(t, bundle)
	if code := Main([]string{"models", "show", bundle}); code != 0 {
		t.Fatalf("models show exit = %d", code)
	}
}

// The CLI cache view is bundle-ref only: a bundle synced by ref is visible and
// no model id column is rendered.
func TestModelsListShowsBundleRefOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	dir := filepath.Join(home, "bundles", "demo", "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{"ref": "flashcli-bundle/demo:1.0.0"})
	if err := os.WriteFile(filepath.Join(dir, ".flashcli_bundle.json"), marker, 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := modelsListCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "BUNDLE REF") || !strings.Contains(out, "flashcli-bundle/demo:1.0.0") {
		t.Fatalf("output is missing the bundle ref:\n%s", out)
	}
	if strings.Contains(out, "MODEL") {
		t.Fatalf("models list must not render a model id column:\n%s", out)
	}
}

// models show prints the bundle ref and no model id.
func TestModelsShowCachedPrintsBundleRef(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	dir := filepath.Join(home, "bundles", "inkling_2_mini", "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref":           "flashrt/inkling_2_mini:1.0.0",
		"model_name":    "thinkingmachines/Inkling-2-Mini",
		"model_version": "1.0.0",
	})
	if err := os.WriteFile(filepath.Join(dir, ".flashcli_bundle.json"), marker, 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := showCachedEnvs(&buf, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "bundle_ref: flashrt/inkling_2_mini:1.0.0") {
		t.Fatalf("output is missing the bundle ref:\n%s", out)
	}
	if strings.Contains(out, "model:") {
		t.Fatalf("models show must not render a model id:\n%s", out)
	}
}

func TestBundleInstallNativeOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	bundle := filepath.Join(home, "demo_exec")
	writeExecBundle(t, bundle)
	// Native-only bundles have no Python deps; install must not build a venv.
	if code := Main([]string{"bundle", "install", bundle}); code != 0 {
		t.Fatalf("bundle install exit = %d", code)
	}
}

func TestPullBadRef(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	if code := Main([]string{"pull", "/no/such/bundle/path"}); code == 0 {
		t.Fatal("pull on a missing ref should fail")
	}
}

func TestWeightsPullBadPath(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	if code := Main([]string{"weights", "pull", "/no/such/bundle"}); code != 1 {
		t.Fatalf("weights pull exit = %d, want 1", code)
	}
}
