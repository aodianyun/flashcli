//go:build windows

package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

func TestWindowsProviderIdentityAndAllocation(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "weights.bin")
	if err := os.WriteFile(first, make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(dir, "hardlink.bin")
	if err := os.Link(first, second); err != nil {
		t.Fatalf("hardlink unavailable: %v", err)
	}
	info, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	provider := windowsDiskUsageProvider{}
	firstID, ok := provider.FileIdentity(first, info)
	if !ok {
		t.Fatal("first file has no Windows identity")
	}
	secondInfo, err := os.Stat(second)
	if err != nil {
		t.Fatal(err)
	}
	secondID, ok := provider.FileIdentity(second, secondInfo)
	if !ok || secondID != firstID {
		t.Fatalf("hardlink identity = %+v (ok=%v), want %+v", secondID, ok, firstID)
	}
	allocated := provider.AllocatedBytes(first, info)
	if allocated <= 0 {
		t.Fatalf("allocated bytes = %d, want > 0", allocated)
	}
	if got := dirUsage(dir, map[fileKey]bool{}); got != allocated {
		t.Fatalf("usage = %d, want one file = %d", got, allocated)
	}
}

func TestWindowsAllocatedBytesFallsBackToLogicalSize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "payload.bin")
	if err := os.WriteFile(path, make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.bin")
	if got := (windowsDiskUsageProvider{}).AllocatedBytes(missing, info); got != info.Size() {
		t.Fatalf("fallback allocation = %d, want logical size %d", got, info.Size())
	}
}

func TestStorageDedupesHardlinksAcrossAreasOnWindows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_BUNDLES_DIR", "")
	t.Setenv("FLASHCLI_MODELS_DIR", "")
	t.Setenv("FLASHCLI_RUNTIMES_DIR", "")
	if err := os.MkdirAll(paths.Runtimes(), 0o755); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(home, "cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(paths.Runtimes(), "torch.bin")
	if err := os.WriteFile(first, make([]byte, 16384), 0o644); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(cache, "torch.bin")
	if err := os.Link(first, second); err != nil {
		t.Fatalf("hardlink unavailable: %v", err)
	}
	info, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	want := (windowsDiskUsageProvider{}).AllocatedBytes(first, info)
	var got int64
	for _, area := range Storage() {
		if area.Name == "runtimes" || area.Name == "cache" {
			got += area.Bytes
		}
	}
	if got != want {
		t.Fatalf("runtimes+cache = %d, want %d (one hardlinked file)", got, want)
	}
}
