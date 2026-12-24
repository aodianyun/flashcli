package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

func writeRuntimeCacheCLIBundle(t *testing.T, capacity float64, payloadSize int) (home, root, derived string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	root = filepath.Join(paths.Bundles(), "demo", "1.0.0")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestData := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "demo",
		"defaults": map[string]any{
			"runtime_cache": map[string]any{"capacity_bytes": capacity},
		},
		"environments": map[string]any{"linux": map[string]any{"runtime": "runtime/linux"}},
	}
	blob, _ := json.Marshal(manifestData)
	if err := os.WriteFile(filepath.Join(root, "flashcli-bundle.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref": "flashcli-bundle/demo:1.0.0", "cache_key": "demo/1.0.0", "bundle_root": root,
		"weights_key": "demo/1.0.0", "model_name": "demo", "model_version": "1.0.0",
	})
	if err := os.WriteFile(filepath.Join(root, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	derived = filepath.Join(paths.Models(), "derived", "demo", "1.0.0")
	if err := os.MkdirAll(derived, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(derived, "cache.bin"), make([]byte, payloadSize), 0o644); err != nil {
		t.Fatal(err)
	}
	return home, root, derived
}

func TestModelsShowAndListRuntimeCache(t *testing.T) {
	_, _, _ = writeRuntimeCacheCLIBundle(t, 100, 150)
	out := cliOutput(t, "models", "list")
	for _, want := range []string{"RUNTIME CACHE", "(over)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("models list missing %q:\n%s", want, out)
		}
	}
	show := cliOutput(t, "models", "show", "flashcli-bundle/demo:1.0.0")
	for _, want := range []string{"runtime_cache:", "size: 150 B", "capacity: 100 B", "status: over_capacity"} {
		if !strings.Contains(show, want) {
			t.Fatalf("models show missing %q:\n%s", want, show)
		}
	}
	du := cliOutput(t, "du")
	if !strings.Contains(du, "runtime_cache") || !strings.Contains(du, "included in models") {
		t.Fatalf("du missing runtime_cache rollup:\n%s", du)
	}
}

func TestModelsShowRuntimeCacheDeclaredOnlyInEnvironmentOverlay(t *testing.T) {
	t.Setenv("FLASHCLI_RUNTIME_ENV_KEY", "linux")
	home, root, _ := writeRuntimeCacheCLIBundle(t, 100, 10)
	data := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "demo",
		"defaults": map[string]any{
			"entry": map[string]any{"run": map[string]any{"module": "run", "attr": "RunEngine"}},
		},
		"environments": map[string]any{
			"linux": map[string]any{
				"runtime":       "runtime/linux",
				"runtime_cache": map[string]any{"capacity_bytes": 100},
			},
		},
	}
	blob, _ := json.Marshal(data)
	if err := os.WriteFile(filepath.Join(root, "flashcli-bundle.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_HOME", home)
	show := cliOutput(t, "models", "show", "flashcli-bundle/demo:1.0.0")
	for _, want := range []string{"runtime_cache:", "capacity: 100 B"} {
		if !strings.Contains(show, want) {
			t.Fatalf("models show missing %q for overlay declaration:\n%s", want, show)
		}
	}
}

func TestBundleCleanRuntimeCacheOnly(t *testing.T) {
	_, root, derived := writeRuntimeCacheCLIBundle(t, 1024, 10)
	cmd := New()
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader("n\n"))
	cmd.SetArgs([]string{"bundle", "clean", "flashcli-bundle/demo:1.0.0", "--runtime-cache"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("runtime-cache confirmation execute: %v", err)
	}
	if !strings.Contains(out.String(), paths.Display(derived)) || !strings.Contains(out.String(), "(10 B)") || !strings.Contains(out.String(), "Continue? [y/N]") {
		t.Fatalf("confirmation output missing derived path/size:\n%s", out.String())
	}
	if _, err := os.Stat(derived); err != nil {
		t.Fatalf("declining confirmation removed derived cache: %v", err)
	}
	if code := Main([]string{"bundle", "clean", "flashcli-bundle/demo:1.0.0", "--runtime-cache", "--yes"}); code != 0 {
		t.Fatalf("clean runtime cache exit=%d", code)
	}
	if _, err := os.Stat(derived); !os.IsNotExist(err) {
		t.Fatalf("derived cache still exists: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("bundle root should be kept: %v", err)
	}
}

func TestBundleCleanRuntimeCacheAllAndConflicts(t *testing.T) {
	_, _, derived := writeRuntimeCacheCLIBundle(t, 1024, 10)
	if code := Main([]string{"bundle", "clean", "--runtime-cache", "--all", "--yes"}); code == 0 {
		t.Fatal("--runtime-cache with --all must fail")
	}
	if code := Main([]string{"bundle", "clean", "--runtime-cache", "--yes"}); code != 0 {
		t.Fatalf("clean all runtime cache exit=%d", code)
	}
	if _, err := os.Stat(derived); !os.IsNotExist(err) {
		t.Fatalf("derived cache still exists: %v", err)
	}
}
