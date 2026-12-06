package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

func optionsTestBundle(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	data := `{
  "format": "flashcli-model-bundle",
  "format_version": 3,
  "protocol_version": 1,
  "name": "options-test",
  "python_abi": "310",
  "entry": {"serve": {"module": "serve", "attr": "ServeEngine"}},
  "python_dependencies": {"pip": []},
  "runtime": {"sm89-cu124-linux-x86_64-py310": "runtime/test"},
  "serve_options": [
    {"name": "max_seq", "type": "integer", "default": 2048, "help": "context"},
    {"name": "device", "type": "string", "default": "cuda:0", "help": "torch device"}
  ]
}`
	if err := os.WriteFile(filepath.Join(dir, "flashcli-bundle.json"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestModelOptionsAPI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	dir := optionsTestBundle(t)
	// A model id resolves to a cached bundle; the external API never receives
	// the local path or bundle ref.
	cacheDir := filepath.Join(home, "bundles", "options-test", "1.0.0")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestBlob, err := os.ReadFile(filepath.Join(dir, "flashcli-bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "flashcli-bundle.json"), manifestBlob, 0o644); err != nil {
		t.Fatal(err)
	}
	model := "xym/options-test:1.0.0"
	if err := flashhub.WriteMarker(cacheDir, map[string]any{
		"source": "flashhub", "repo_url": "https://example.test/api/v1/repos/" + model,
		"cache_key": "options-test/1.0.0", "bundle_root": cacheDir, "ref": model,
	}); err != nil {
		t.Fatal(err)
	}
	s := &Server{ServeSettings: newServeSettingsStore(""), Catalog: identityCatalog{}}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models/options?model="+url.QueryEscape(model), nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d: %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["host"] != "127.0.0.1" || got["model"] != model {
		t.Fatalf("GET = %v", got)
	}
	options, _ := got["options"].([]any)
	if len(options) != 2 {
		t.Fatalf("options = %s", rec.Body.String())
	}

	put := `{"model":` + quoteJSON(model) + `,"host":"0.0.0.0","port":0,"options":{"max_seq":"8192","device":"cuda:1"}}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/models/options", stringsReader(put))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d: %s", rec.Code, rec.Body.String())
	}
	saved := s.ServeSettings.Get(model)
	if saved.Host != "0.0.0.0" || saved.Options["max_seq"] != "8192" {
		t.Fatalf("saved = %+v", saved)
	}

	// Invalid values are rejected.
	bad := `{"model":` + quoteJSON(model) + `,"options":{"max_seq":"nope"}}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/models/options", stringsReader(bad))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid PUT status = %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/models/options?model="+url.QueryEscape(model), nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d", rec.Code)
	}
	if got := s.ServeSettings.Get(model); got.Host != "" || len(got.Options) != 0 {
		t.Fatalf("reset settings = %+v", got)
	}
}

func TestLoadPassesSavedServeOptions(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	dir := optionsTestBundle(t)
	store := newServeSettingsStore("")
	if err := store.Set(dir, ModelServeSettings{
		Host:    "0.0.0.0",
		Options: map[string]string{"max_seq": "8192"},
	}); err != nil {
		t.Fatal(err)
	}
	l := &optionFakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{ServeSettings: store})
	if _, err := m.Load(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if l.opts.Host != "127.0.0.1" {
		t.Fatalf("host = %q (child must bind loopback)", l.opts.Host)
	}
	if l.opts.Port <= 0 {
		t.Fatalf("port = %d", l.opts.Port)
	}
	found := false
	for i := 0; i+1 < len(l.opts.Flags); i++ {
		if l.opts.Flags[i] == "--max-seq" && l.opts.Flags[i+1] == "8192" {
			found = true
		}
	}
	if !found {
		t.Fatalf("flags = %#v", l.opts.Flags)
	}
}

type optionFakeLauncher struct {
	opts LoadOptions
}

func (l *optionFakeLauncher) Start(context.Context, string, int) (ServeProcess, error) {
	return &fakeServe{ref: "x", endpoint: "http://127.0.0.1:1"}, nil
}

func (l *optionFakeLauncher) StartWithOptions(_ context.Context, ref string, opts LoadOptions) (ServeProcess, error) {
	l.opts = opts
	return &fakeServe{ref: ref, endpoint: "http://127.0.0.1:1"}, nil
}

func quoteJSON(s string) string {
	blob, _ := json.Marshal(s)
	return string(blob)
}

func stringsReader(s string) *strings.Reader { return strings.NewReader(s) }
