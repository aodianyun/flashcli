package apps

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func modelCatalogServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/models/google/gemma-4-E2B-it":
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"id":43,"name":"gemma4_e2b_it","version":"1.0.1","organization":{"name":"xym"}}}`))
		case "/models":
			// Search rows may omit the concrete version; the model endpoint
			// supplies the latest version.
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"list":[{"id":43,"name":"gemma4_e2b_it","model_name":"google/gemma-4-E2B-it","organization":{"name":"xym"}}],"total":1}}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestFlashHubSampleBundleAliasesResolveAsModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/models/XHToken/Spark-X2.6-4B":
			_, _ = w.Write([]byte(`{"code":0,"data":{"name":"spark_x26_4b","version":"1.0.7","organization":{"name":"xym"}}}`))
		case "/models/google/gemma-4-E2B-it":
			_, _ = w.Write([]byte(`{"code":0,"data":{"name":"gemma4_e2b_it","version":"1.0.1","organization":{"name":"xym"}}}`))
		case "/models/thinkingmachines/Inkling-2-Mini":
			_, _ = w.Write([]byte(`{"code":0,"data":{"name":"inkling_2_mini","version":"1.0.0","organization":{"name":"flashrt"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	// These are the three legacy `bundle` values used by the live dsh manifest.
	// Under the current standard they are all model refs, so every one must
	// resolve through the catalog (no bundle-ref pass-through).
	cases := map[string]string{
		"XHToken/Spark-X2.6-4B:1.0.7":     "xym/spark_x26_4b:1.0.7",
		"google/gemma-4-E2B-it:1.0.1":     "xym/gemma4_e2b_it:1.0.1",
		"thinkingmachines/Inkling-2-Mini": "flashrt/inkling_2_mini:1.0.0",
	}
	for ref, want := range cases {
		got, err := ResolveBundleRef(context.Background(), ref)
		if err != nil || got != want {
			t.Fatalf("ResolveBundleRef(%q) = %q, %v; want %q", ref, got, err, want)
		}
	}
}

func TestResolveBundleRefModel(t *testing.T) {
	srv := modelCatalogServer(t)
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	got, err := ResolveBundleRef(context.Background(), "google/gemma-4-E2B-it:1.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "xym/gemma4_e2b_it:1.0.1" {
		t.Fatalf("resolved = %q", got)
	}
}

func TestResolveBundleRefModelWithoutVersion(t *testing.T) {
	srv := modelCatalogServer(t)
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	got, err := ResolveBundleRef(context.Background(), "google/gemma-4-E2B-it")
	if err != nil {
		t.Fatal(err)
	}
	if got != "xym/gemma4_e2b_it:1.0.1" {
		t.Fatalf("resolved = %q", got)
	}
}

func TestResolveBundleRefBareNameRejected(t *testing.T) {
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", "http://127.0.0.1:1")
	if _, err := ResolveBundleRef(context.Background(), "gemma4_e2b_it"); err == nil {
		t.Fatal("a bare model name has no standard endpoint and must be rejected")
	}
}

func TestResolveBundleRefUnknownVersionedFails(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	if _, err := ResolveBundleRef(context.Background(), "xym/gemma4_e2b_it:1.0.1"); err == nil {
		t.Fatal("expected an error for an unresolvable model ref")
	}
}

func TestResolveBundleRefVersionlessModelFailsClearly(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	if _, err := ResolveBundleRef(context.Background(), "xym/gemma4_e2b_it"); err == nil {
		t.Fatal("expected an error for an unresolvable versionless ref")
	}
}

func TestResolveBundleRefNamespacedDoesNotSearch(t *testing.T) {
	var searched atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/models":
			// The catalog has this model under google/, not acme/. If the
			// resolver searched, it would silently accept this row.
			searched.Store(true)
			_, _ = w.Write([]byte(`{"code":0,"data":{"list":[{"id":43,"name":"gemma4_e2b_it","model_name":"google/gemma-4-E2B-it","version":"1.0.1","organization":{"name":"xym"}}],"total":1}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	if _, err := ResolveBundleRef(context.Background(), "acme/gemma4_e2b_it:1.0.1"); err == nil {
		t.Fatal("a namespaced ref that does not resolve directly must fail")
	}
	if searched.Load() {
		t.Fatal("a namespaced ref must not fall back to a bare-name search")
	}
}

func TestResolveBundleRefMalformedFails(t *testing.T) {
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", "http://127.0.0.1:1")
	if _, err := ResolveBundleRef(context.Background(), "a/b/c:1.0.0"); err == nil {
		t.Fatal("multi-segment ref must be rejected instead of passed through")
	}
}

func TestResolveBundleRefPinnedVersionHonored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// The catalog ignores the ?version= filter and returns the latest.
		_, _ = w.Write([]byte(`{"code":0,"data":{"name":"gemma4_e2b_it","version":"1.0.2","organization":{"name":"xym"}}}`))
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	if _, err := ResolveBundleRef(context.Background(), "google/gemma-4-E2B-it:1.0.1"); err == nil {
		t.Fatal("a pinned version answered with another version must error")
	}
}

func TestResolveBundleRefLocalPath(t *testing.T) {
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", "http://127.0.0.1:1")
	const local = "./bundles/demo"
	got, err := ResolveBundleRef(context.Background(), local)
	if err != nil {
		t.Fatal(err)
	}
	if got != local {
		t.Fatalf("local path changed to %q", got)
	}
}
