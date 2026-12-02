package nativeabi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/nativeexec"
)

func TestV1BaseSize(t *testing.T) {
	// x86_64 v1 baseline ends after `release` (offset 120 + 8).
	if V1BaseSize != 128 {
		t.Fatalf("V1BaseSize = %d, want 128", V1BaseSize)
	}
}

func TestSpecFromEntry(t *testing.T) {
	entry := &manifest.EntrySpec{Kind: "native-abi", Native: map[string]any{
		"library": "{runtime_dir}/libx.so", "preload": []any{"a.so", "b.so"},
	}}
	spec, err := SpecFromEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	if spec.OpenSymbol != DefaultOpenSymbol || len(spec.Preload) != 2 {
		t.Fatalf("unexpected spec: %+v", spec)
	}
}

func TestResolveGlobErrors(t *testing.T) {
	ph := nativeexec.Placeholders{}
	if _, err := resolveGlob(ph, "/no/such/dir/*.so"); err == nil {
		t.Fatal("expected no-match error")
	}
	dir := t.TempDir()
	for _, name := range []string{"a.so", "b.so"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := resolveGlob(ph, filepath.Join(dir, "*.so")); err == nil {
		t.Fatal("expected ambiguous error")
	}
}
