package host

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

// An admission check must be able to read resources.min_vram_mib before the
// bundle tree is downloaded.
func TestBundleManifestFetchesOnlyTheManifest(t *testing.T) {
	manifest := map[string]any{
		"format": "flashcli-model-bundle", "format_version": 4, "protocol_version": 1,
		"name": "one",
		"defaults": map[string]any{
			"python_abi": "312",
			"entry":      map[string]any{"run": map[string]any{"kind": "python", "module": "run", "attr": "RunEngine"}},
		},
		"environments": map[string]any{"sm89-cu124-linux-x86_64-py312": map[string]any{"runtime": "runtime/x"}},
		"resources":    map[string]any{"min_vram_mib": 10240},
	}
	blob, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sum := md5.Sum(blob)
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/api/v1/repos/ns/one:1.0.0", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"files": []map[string]any{{
				"download_url": srv.URL + "/manifest",
				"file_name":    "flashcli-bundle.json",
				"file_size":    len(blob),
				"md5_hash":     hex.EncodeToString(sum[:]),
			}}},
		})
	})
	mux.HandleFunc("/manifest", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(blob)
	})
	t.Setenv("FLASHCLI_FLASHHUB_API", srv.URL+"/api/v1/repos")
	t.Setenv("FLASHCLI_HOME", t.TempDir())

	m, root, err := BundleManifest("ns/one:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Resources().MinVRAMMiB; got != 10240 {
		t.Fatalf("min_vram_mib = %d", got)
	}
	if root == "" {
		t.Fatal("root should identify where the manifest was read")
	}
	entries, err := os.ReadDir(paths.Bundles())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("bundle cache was populated before admission: %v", entries)
	}
}
