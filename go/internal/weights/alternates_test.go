package weights

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/manifest"
)

func alternatesManifest(primarySource, altSource, altRepo string) *manifest.Manifest {
	primary := map[string]any{
		"source":         primarySource,
		"repo":           "org/model",
		"revision":       "1111111111111111111111111111111111111111",
		"allow_patterns": []any{"*.json", "*.safetensors"},
	}
	return &manifest.Manifest{
		FormatVersion: 4,
		Name:          "demo",
		Root:          "/bundle/demo",
		Raw: map[string]any{
			"weights": primary,
			"extra_weights": map[string]any{
				"tokenizer": map[string]any{
					"source": "huggingface", "repo": "org/tok", "revision": "2222222222222222222222222222222222222222",
					"allow_patterns": []any{"tokenizer.json"},
				},
			},
		},
	}
}

func withAlternate(m *manifest.Manifest, source, repo, revision, endpoint string) *manifest.Manifest {
	block := m.Raw["weights"].(map[string]any)
	block["alternates"] = map[string]any{
		"source": source, "repo": repo, "revision": revision, "endpoint": endpoint,
	}
	return m
}

func setPrimaryEndpoint(m *manifest.Manifest, endpoint string) *manifest.Manifest {
	block := m.Raw["weights"].(map[string]any)
	block["endpoint"] = endpoint
	return m
}

func TestSpecAlternatesShareFiltersAndStoreKeys(t *testing.T) {
	m := alternatesManifest("huggingface", "modelscope", "ms/model")
	block := m.Raw["weights"].(map[string]any)
	block["alternates"] = map[string]any{
		"source": "modelscope", "repo": "ms/model", "revision": "3333333333333333333333333333333333333333",
	}
	spec := SpecFromMap(block)
	if spec.Alternate == nil || spec.Alternate.Source != "modelscope" || spec.Alternate.Repo != "ms/model" {
		t.Fatalf("alternate = %+v", spec.Alternate)
	}
	if len(spec.Alternate.AllowPatterns) != 2 {
		t.Fatalf("alternate must inherit shared filters: %+v", spec.Alternate.AllowPatterns)
	}
	keys := make([]string, 0, 2)
	for _, c := range spec.CandidateSpecs() {
		keys = append(keys, StoreKeyForSpec(m, "1.0.0", c))
	}
	if len(keys) != 2 || !strings.HasPrefix(keys[0], "store/huggingface/") || !strings.HasPrefix(keys[1], "store/modelscope/ms__model@") {
		t.Fatalf("source-specific keys = %v", keys)
	}
	if keys[0] != StoreKeyFor(m, "1.0.0") {
		t.Fatalf("primary StoreKeyFor = %q, candidate = %q", StoreKeyFor(m, "1.0.0"), keys[0])
	}
}

func TestOrderedCandidatesMirrorAndOverride(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "")
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "")
	m := alternatesManifest("huggingface", "", "")
	spec := SpecFromMap(m.Raw["weights"].(map[string]any))
	spec.Alternate = &Spec{Source: "modelscope", Repo: "ms/model", Revision: "3333333333333333333333333333333333333333"}
	ordered, err := OrderedCandidates(spec)
	if err != nil {
		t.Fatal(err)
	}
	if ordered[0].Source != "modelscope" || ordered[1].Source != "huggingface" {
		t.Fatalf("mirror on order = %+v", ordered)
	}
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	ordered, err = OrderedCandidates(spec)
	if err != nil {
		t.Fatal(err)
	}
	if ordered[0].Source != "huggingface" {
		t.Fatalf("mirror off order = %+v", ordered)
	}
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "modelscope")
	ordered, err = OrderedCandidates(spec)
	if err != nil || ordered[0].Source != "modelscope" {
		t.Fatalf("override order = %+v err=%v", ordered, err)
	}
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "bogus")
	if _, err := OrderedCandidates(spec); err == nil {
		t.Fatal("invalid FLASHCLI_WEIGHTS_SOURCE must fail")
	}
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "modelscope")
	single := SpecFromMap(alternatesManifest("huggingface", "", "").Raw["weights"].(map[string]any))
	ordered, err = OrderedCandidates(single)
	if err != nil || len(ordered) != 1 || ordered[0].Source != "huggingface" {
		t.Fatalf("single-source block must keep its declared source: %+v err=%v", ordered, err)
	}
}

func TestDownloadBundleLocalFirstFindsAlternateCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_NO_MIRROR", "1") // prefer HF, but MS cache exists
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "auto")
	m := alternatesManifest("huggingface", "", "")
	block := m.Raw["weights"].(map[string]any)
	block["alternates"] = map[string]any{
		"source": "modelscope", "repo": "ms/model", "revision": "3333333333333333333333333333333333333333",
	}
	mainSpec := SpecFromMap(block)
	msSpec := mainSpec.CandidateSpecs()[1]
	msKey := StoreKeyForSpec(m, "1.0.0", msSpec)
	checkpoint := filepath.Join(home, "models", filepath.FromSlash(msKey))
	writeFile(t, filepath.Join(checkpoint, "config.json"), "{}")
	writeFile(t, filepath.Join(checkpoint, "model.safetensors"), "weights")
	if err := writeDownloadManifestFor(checkpoint, "modelscope", "ms/model", "3333333333333333333333333333333333333333", []remoteFile{
		{Path: "config.json", Size: 2},
		{Path: "model.safetensors", Size: 7},
	}); err != nil {
		t.Fatal(err)
	}
	// No network endpoint is valid; reuse must win before any download.
	block["endpoint"] = "http://127.0.0.1:1"
	block["alternates"] = map[string]any{
		"source": "modelscope", "repo": "ms/model", "revision": "3333333333333333333333333333333333333333",
		"endpoint": "http://127.0.0.1:1",
	}
	delete(m.Raw, "extra_weights")
	got, err := DownloadBundle(context.Background(), m, "1.0.0", "", true, false)
	if err != nil {
		t.Fatalf("DownloadBundle: %v", err)
	}
	if got != checkpoint {
		t.Fatalf("checkpoint = %q want alternate cache %q", got, checkpoint)
	}
}

func TestDownloadBundleMirrorOnChoosesModelscopeAndNoFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "")
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "auto")
	t.Setenv("FLASHCLI_WEIGHTS_DOWNLOAD_RETRIES", "1")

	msHits := atomic.Int32{}
	ms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msHits.Add(1)
		http.Error(w, "ms down", http.StatusNotFound)
	}))
	defer ms.Close()
	hfHits := atomic.Int32{}
	hf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hfHits.Add(1)
		http.Error(w, "unexpected hf hit", http.StatusInternalServerError)
	}))
	defer hf.Close()

	m := alternatesManifest("huggingface", "", "")
	block := m.Raw["weights"].(map[string]any)
	block["endpoint"] = hf.URL
	block["alternates"] = map[string]any{
		"source": "modelscope", "repo": "ms/model", "revision": "3333333333333333333333333333333333333333",
		"endpoint": ms.URL,
	}
	_, err := DownloadBundle(context.Background(), m, "1.0.0", "", true, false)
	if err == nil {
		t.Fatal("expected ModelScope failure")
	}
	if msHits.Load() == 0 {
		t.Fatal("ModelScope was not attempted")
	}
	if hfHits.Load() != 0 {
		t.Fatalf("no cross-source fallback allowed, HF hits=%d", hfHits.Load())
	}
}

func TestDownloadBundleSelectsAndDownloadsModelscope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "")
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "auto")
	contents := map[string]string{"config.json": "{}", "model.safetensors": "msweights"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models/ms/model/repo/files":
			if r.URL.Query().Get("PageNumber") != "1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"Code": 200, "Data": map[string]any{"Files": []any{}}})
				return
			}
			files := []map[string]any{{"Path": "config.json", "Type": "blob", "Size": 2}, {"Path": "model.safetensors", "Type": "blob", "Size": 9}}
			_ = json.NewEncoder(w).Encode(map[string]any{"Code": 200, "Data": map[string]any{"Files": files}})
		case "/api/v1/models/ms/model/repo":
			body := contents[r.URL.Query().Get("FilePath")]
			if body == "" {
				http.NotFound(w, r)
				return
			}
			serveRange(w, r, body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m := alternatesManifest("huggingface", "", "")
	block := m.Raw["weights"].(map[string]any)
	block["endpoint"] = "http://127.0.0.1:1"
	block["alternates"] = map[string]any{
		"source": "modelscope", "repo": "ms/model", "revision": "3333333333333333333333333333333333333333",
		"endpoint": srv.URL,
	}
	// A separate source-specific cache from the non-selected source is not used
	// and must not be destroyed (it may be shared by another bundle).
	hfSpec := Spec{Source: "huggingface", Repo: "org/model", Revision: "1111111111111111111111111111111111111111"}
	hfDir := filepath.Join(home, "models", filepath.FromSlash(StoreKeyForSpec(m, "1.0.0", hfSpec)))
	writeFile(t, filepath.Join(hfDir, "other-bundle.bin"), "keep")

	// Remove extra_weights from this focused test.
	delete(m.Raw, "extra_weights")
	got, err := DownloadBundle(context.Background(), m, "1.0.0", "", true, false)
	if err != nil {
		t.Fatalf("DownloadBundle: %v", err)
	}
	msSpec := Spec{Source: "modelscope", Repo: "ms/model", Revision: "3333333333333333333333333333333333333333"}
	msKey := StoreKeyForSpec(m, "1.0.0", msSpec)
	want := filepath.Join(home, "models", filepath.FromSlash(msKey))
	if got != want {
		t.Fatalf("checkpoint = %q want %q", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(got, "model.safetensors")); string(b) != "msweights" {
		t.Fatalf("downloaded content = %q", b)
	}
	man, ok := readDownloadManifestFor(got, "modelscope", "ms/model")
	if !ok || man.Source != "modelscope" {
		t.Fatalf("manifest = %+v ok=%v", man, ok)
	}
	if _, err := os.Stat(filepath.Join(hfDir, "other-bundle.bin")); err != nil {
		t.Fatalf("non-selected source cache must be preserved: %v", err)
	}
}

func TestDownloadBundleFreshMirrorOffDownloadsHuggingFace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	t.Setenv("FLASHCLI_USE_MIRROR", "")
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "auto")
	t.Setenv("FLASHCLI_WEIGHTS_DOWNLOAD_RETRIES", "1")
	contents := map[string]string{"config.json": "{}", "model.safetensors": "hfweights"}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch {
		case strings.Contains(r.URL.Path, "/tree/"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"type": "file", "path": "config.json", "size": len(contents["config.json"])},
				{"type": "file", "path": "model.safetensors", "size": len(contents["model.safetensors"])},
			})
		case strings.Contains(r.URL.Path, "/resolve/"):
			name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			serveRange(w, r, contents[name])
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m := alternatesManifest("huggingface", "", "")
	block := m.Raw["weights"].(map[string]any)
	block["endpoint"] = srv.URL
	block["alternates"] = map[string]any{
		"source": "modelscope", "repo": "ms/model", "revision": "3333333333333333333333333333333333333333",
		"endpoint": "http://127.0.0.1:1",
	}
	delete(m.Raw, "extra_weights")
	got, err := DownloadBundle(context.Background(), m, "1.0.0", "", true, false)
	if err != nil {
		t.Fatalf("DownloadBundle: %v", err)
	}
	if !strings.Contains(filepath.ToSlash(got), "/store/huggingface/") {
		t.Fatalf("checkpoint = %q, want huggingface store", got)
	}
	if b, _ := os.ReadFile(filepath.Join(got, "model.safetensors")); string(b) != "hfweights" {
		t.Fatalf("content = %q", b)
	}
	if hits.Load() == 0 {
		t.Fatal("expected huggingface server to be used")
	}
}

func TestPrepareBundleExtraPullAlternateSelectedByMirror(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "")
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "auto")
	m := alternatesManifest("huggingface", "", "")
	block := m.Raw["weights"].(map[string]any)
	delete(block, "alternates")
	// Main weights ready locally in the primary HF store.
	primarySpec := SpecFromMap(block)
	primaryKey := StoreKeyForSpec(m, "1.0.0", primarySpec)
	checkpoint := filepath.Join(home, "models", filepath.FromSlash(primaryKey))
	writeFile(t, filepath.Join(checkpoint, "config.json"), "{}")
	writeFile(t, filepath.Join(checkpoint, "model.safetensors"), "hfweights")
	delete(m.Raw, "extra_weights")

	extra := "extra-data"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models/ms/extra/repo/files":
			if r.URL.Query().Get("PageNumber") != "1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"Code": 200, "Data": map[string]any{"Files": []any{}}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Code": 200, "Data": map[string]any{
				"Files": []map[string]any{{"Path": "extra.bin", "Type": "blob", "Size": len(extra)}},
			}})
		case "/api/v1/models/ms/extra/repo":
			serveRange(w, r, extra)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	m.Raw["extra_pull"] = map[string]any{
		"resource": map[string]any{
			"source": "huggingface", "repo": "org/extra",
			"revision":       "5555555555555555555555555555555555555555",
			"cache_name":     "demo-resource",
			"allow_patterns": []any{"extra.bin"},
			"endpoint":       "http://127.0.0.1:1",
			"alternates": map[string]any{
				"source": "modelscope", "repo": "ms/extra",
				"revision": "6666666666666666666666666666666666666666",
				"endpoint": srv.URL,
			},
		},
	}
	if _, _, err := PrepareBundle(context.Background(), m, "1.0.0", "", true, false); err != nil {
		t.Fatalf("PrepareBundle: %v", err)
	}
	dest := filepath.Join(home, "models", "demo-resource")
	if b, _ := os.ReadFile(filepath.Join(dest, "extra.bin")); string(b) != extra {
		t.Fatalf("extra_pull content = %q", b)
	}
	man, ok := readDownloadManifestFor(dest, "modelscope", "ms/extra")
	if !ok || man.Source != "modelscope" {
		t.Fatalf("extra_pull manifest = %+v ok=%v", man, ok)
	}
}

func TestDownloadBundleExtraWeightsAlternateSelectedAfterLocalMainHit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_USE_MIRROR", "1")
	t.Setenv("FLASHCLI_NO_MIRROR", "")
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "auto")

	m := alternatesManifest("huggingface", "", "")
	block := m.Raw["weights"].(map[string]any)
	delete(block, "alternates")
	// Local primary main weights are ready (legacy cache, no manifest).
	primarySpec := SpecFromMap(block)
	primaryKey := StoreKeyForSpec(m, "1.0.0", primarySpec)
	checkpoint := filepath.Join(home, "models", filepath.FromSlash(primaryKey))
	writeFile(t, filepath.Join(checkpoint, "config.json"), "{}")
	writeFile(t, filepath.Join(checkpoint, "model.safetensors"), "hfweights")

	// Extra_weights declares a ModelScope alternate, served by local test server.
	tok := `{"ok":true}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models/ms/tok/repo/files":
			if r.URL.Query().Get("PageNumber") != "1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"Code": 200, "Data": map[string]any{"Files": []any{}}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Code": 200, "Data": map[string]any{
				"Files": []map[string]any{{"Path": "tokenizer.json", "Type": "blob", "Size": len(tok)}},
			}})
		case "/api/v1/models/ms/tok/repo":
			serveRange(w, r, tok)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	extra := m.Raw["extra_weights"].(map[string]any)["tokenizer"].(map[string]any)
	extra["endpoint"] = "http://127.0.0.1:1"
	extra["alternates"] = map[string]any{
		"source": "modelscope", "repo": "ms/tok",
		"revision": "4444444444444444444444444444444444444444",
		"endpoint": srv.URL,
	}
	got, err := DownloadBundle(context.Background(), m, "1.0.0", "", true, false)
	if err != nil {
		t.Fatalf("DownloadBundle: %v", err)
	}
	if got != checkpoint {
		t.Fatalf("checkpoint = %q want %q", got, checkpoint)
	}
	extraDest := filepath.Join(checkpoint, "extra", "tokenizer")
	if b, _ := os.ReadFile(filepath.Join(extraDest, "tokenizer.json")); string(b) != tok {
		t.Fatalf("extra tokenizer = %q", b)
	}
	man, ok := readDownloadManifestFor(extraDest, "modelscope", "ms/tok")
	if !ok || man.Source != "modelscope" {
		t.Fatalf("extra manifest = %+v ok=%v", man, ok)
	}
}

func TestDownloadReconcilesSourceMismatchEvenWithSameSizeFile(t *testing.T) {
	body := "NEW!"
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tree/main"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"type": "file", "path": "config.json", "size": 2},
				{"type": "file", "path": "model.safetensors", "size": len(body)},
			})
		case strings.HasSuffix(r.URL.Path, "/model.safetensors"):
			hits.Add(1)
			serveRange(w, r, body)
		case strings.HasSuffix(r.URL.Path, "/config.json"):
			serveRange(w, r, "{}")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "config.json"), "{}")
	writeFile(t, filepath.Join(dest, "model.safetensors"), "OLD!")
	if err := writeDownloadManifestFor(dest, "modelscope", "org/model", "old", []remoteFile{
		{Path: "config.json", Size: 2},
		{Path: "model.safetensors", Size: int64(len(body))},
	}); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Source: "huggingface", Repo: "org/model", Revision: "main", Endpoint: srv.URL}
	if err := Download(context.Background(), spec, dest, true, true); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("source-mismatched file must be re-downloaded, hits=%d", hits.Load())
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "model.safetensors")); string(b) != body {
		t.Fatalf("content = %q", b)
	}
}

func TestWeightsDownloadRetryUsesSingleEnv(t *testing.T) {
	t.Setenv("FLASHCLI_WEIGHTS_DOWNLOAD_RETRIES", "2")
	t.Setenv("FLASHCLI_HF_RETRY_DELAY", "0")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	spec := Spec{Source: "huggingface", Repo: "repo", Revision: "main", Endpoint: srv.URL}
	if err := downloadHuggingFace(context.Background(), spec, t.TempDir(), true, true); err == nil {
		t.Fatal("expected failure")
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("hits = %d, want 2 (single retry env)", got)
	}
}

func TestDownloadReconcilesMismatchedFilesAndPartials(t *testing.T) {
	keep := "KEEP"
	changed := "NEW!"
	newFile := "BODY"
	var keepRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tree/main"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"type": "file", "path": "keep.bin", "size": len(keep)},
				{"type": "file", "path": "changed.bin", "size": len(changed)},
				{"type": "file", "path": "new.bin", "size": len(newFile)},
			})
		case strings.HasSuffix(r.URL.Path, "/keep.bin"):
			keepRequests.Add(1)
			serveRange(w, r, keep)
		case strings.HasSuffix(r.URL.Path, "/changed.bin"):
			serveRange(w, r, changed)
		case strings.HasSuffix(r.URL.Path, "/new.bin"):
			serveRange(w, r, newFile)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "keep.bin"), keep)
	writeFile(t, filepath.Join(dest, "changed.bin"), "OLD!!")
	writeFile(t, filepath.Join(dest, "stale.bin"), "STALE")
	writeFile(t, filepath.Join(dest, "stale.bin.incomplete"), "part")
	writeFile(t, filepath.Join(dest, "stale.bin.incomplete.part0"), "chunk")
	if err := writeDownloadManifestFor(dest, "huggingface", "repo", "oldrev", []remoteFile{
		{Path: "keep.bin", Size: int64(len(keep))},
		{Path: "changed.bin", Size: 5},
		{Path: "stale.bin", Size: 5},
	}); err != nil {
		t.Fatal(err)
	}
	spec := Spec{
		Source: "huggingface", Repo: "repo", Revision: "main", Endpoint: srv.URL,
		AllowPatterns: []string{"keep.bin", "changed.bin", "new.bin"},
	}
	if err := Download(context.Background(), spec, dest, true, true); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "keep.bin")); string(b) != keep {
		t.Fatalf("keep = %q", b)
	}
	if got := keepRequests.Load(); got != 0 {
		t.Fatalf("matching file was re-downloaded (%d requests)", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "changed.bin")); string(b) != changed {
		t.Fatalf("changed = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "new.bin")); string(b) != newFile {
		t.Fatalf("new = %q", b)
	}
	for _, stale := range []string{"stale.bin", "stale.bin.incomplete", "stale.bin.incomplete.part0"} {
		if _, err := os.Stat(filepath.Join(dest, stale)); err == nil {
			t.Fatalf("stale artifact not cleaned: %s", stale)
		}
	}
	man, ok := readDownloadManifestFor(dest, "huggingface", "repo")
	if !ok || man.Source != "huggingface" {
		t.Fatalf("manifest = %+v ok=%v", man, ok)
	}
}

func TestStoreKeyAlternateDefaultsMatchProtocolKey(t *testing.T) {
	m := &manifest.Manifest{FormatVersion: 4, Name: "demo", Raw: map[string]any{
		"weights": map[string]any{
			"source": "huggingface", "repo": "org/model",
			"revision":   "1111111111111111111111111111111111111111",
			"alternates": map[string]any{"source": "modelscope", "repo": "ms/model"},
		},
	}}
	spec := SpecFromMap(m.Raw["weights"].(map[string]any))
	alt := spec.CandidateSpecs()[1]
	got := StoreKeyForSpec(m, "", alt)
	want := "store/modelscope/ms__model@main-71cf9cbe"
	if got != want {
		t.Fatalf("alternate key = %q want %q", got, want)
	}
}

func TestCleanupStalePartialHandlesExpectedIncompleteName(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "weird.incomplete"), "data")
	writeFile(t, filepath.Join(dir, "stale.incomplete"), "old")
	writeFile(t, filepath.Join(dir, "weird.incomplete.incomplete.part0"), "chunk")
	expected := map[string]int64{"weird.incomplete": 4}
	cleanupStalePartialArtifacts(dir, expected)
	if _, err := os.Stat(filepath.Join(dir, "weird.incomplete")); err != nil {
		t.Fatalf("expected file with .incomplete name removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "weird.incomplete.incomplete.part0")); err != nil {
		t.Fatalf("partial for expected .incomplete file removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "stale.incomplete")); !os.IsNotExist(err) {
		t.Fatalf("stale partial not removed: %v", err)
	}
}

func TestSelectSourceNoFallbackErrorMessage(t *testing.T) {
	m := alternatesManifest("huggingface", "", "")
	spec := SpecFromMap(m.Raw["weights"].(map[string]any))
	spec.Alternate = &Spec{Source: "modelscope", Repo: "ms/model", Revision: "x"}
	// sanity: error text for invalid source mentions declared sources
	t.Setenv("FLASHCLI_WEIGHTS_SOURCE", "bogus")
	_, err := OrderedCandidates(spec)
	if err == nil || !strings.Contains(err.Error(), "FLASHCLI_WEIGHTS_SOURCE") {
		t.Fatalf("err = %v", err)
	}
}
