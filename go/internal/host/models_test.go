package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

func TestEmptyCache(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	bundles, err := ListCachedBundles()
	if err != nil {
		t.Fatal(err)
	}
	if len(bundles) != 0 {
		t.Fatalf("bundles=%v", bundles)
	}
	areas := Storage()
	if len(areas) == 0 {
		t.Fatal("expected storage areas")
	}
}

func TestBundleServes(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "flashcli-bundle.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"entry":{"run":{"module":"run"},"serve":{"module":"serve"}}}`)
	if !bundleServes(dir) {
		t.Fatal("top-level serve entry not detected")
	}
	write(`{"entry":{"run":{"module":"run"}}}`)
	if bundleServes(dir) {
		t.Fatal("run-only bundle reported as serve")
	}
	write(`{"defaults":{"entry":{"run":{"module":"run"}}}}`)
	if bundleServes(dir) {
		t.Fatal("run-only defaults.entry reported as serve")
	}
	write(`{"defaults":{"entry":{"run":{"module":"run"},"serve":{"module":"serve"}}}}`)
	if !bundleServes(dir) {
		t.Fatal("defaults.entry serve entry not detected")
	}
	write(`{"environments":{"sm89-cu124-linux-x86_64-py312":{"entry":{"run":{},"serve":{}}}}}`)
	if !bundleServes(dir) {
		t.Fatal("environment serve entry not detected")
	}
	if bundleServes(filepath.Join(dir, "missing")) {
		t.Fatal("missing bundle reported as serve")
	}
}

func TestBundleMarkerValid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, flashhub.MarkerName)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if bundleMarkerValid(path) {
		t.Fatal("missing/empty marker accepted")
	}
	write("")
	if bundleMarkerValid(path) {
		t.Fatal("empty marker accepted")
	}
	write("{not json")
	if bundleMarkerValid(path) {
		t.Fatal("truncated marker accepted")
	}
	write(`{"ref":"xym/demo:1.0.0","cache_key":"demo/1.0.0"}`)
	if bundleMarkerValid(path) {
		t.Fatal("marker without a bundle root accepted")
	}
	write(`{"ref":"xym/demo:1.0.0","cache_key":"demo/1.0.0","bundle_root":"/tmp/demo"}`)
	if !bundleMarkerValid(path) {
		t.Fatal("valid marker rejected")
	}
}

func TestModelReadyRequiresVisibleMarker(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	if err := ModelReady("xym/demo:1.0.0"); err == nil {
		t.Fatal("missing cache was reported ready")
	}
	dir := filepath.Join(paths.Bundles(), "demo", "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, flashhub.MarkerName), []byte("{truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ModelReady("xym/demo:1.0.0"); err == nil {
		t.Fatal("truncated marker was reported ready")
	}
}
