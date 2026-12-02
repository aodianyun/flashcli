package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/runtime"
)

// ListModels reads runtime sizes for every cached model; the WebSocket relies
// on that being cached between cache mutations.
func TestRuntimeSizeCacheInvalidates(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	InvalidateCaches()
	id := "cache-runtime"
	dir := runtime.Dir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	first := runtimeSize(id)
	if first < 4096 {
		t.Fatalf("runtime size = %d", first)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	if cached := runtimeSize(id); cached != first {
		t.Fatalf("size cache miss: %d -> %d", first, cached)
	}
	InvalidateCaches()
	if refreshed := runtimeSize(id); refreshed <= first {
		t.Fatalf("invalidate did not refresh: %d -> %d", first, refreshed)
	}
}
