package apps

import (
	"context"
	"net/http"
	"net/http/httptest"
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

func TestResolveBundleRefBareName(t *testing.T) {
	srv := modelCatalogServer(t)
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	got, err := ResolveBundleRef(context.Background(), "gemma4_e2b_it")
	if err != nil {
		t.Fatal(err)
	}
	if got != "xym/gemma4_e2b_it:1.0.1" {
		t.Fatalf("resolved = %q", got)
	}
}

func TestResolveBundleRefLegacyBundlePassThrough(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	const bundle = "xym/gemma4_e2b_it:1.0.1"
	got, err := ResolveBundleRef(context.Background(), bundle)
	if err != nil {
		t.Fatal(err)
	}
	if got != bundle {
		t.Fatalf("legacy bundle changed to %q", got)
	}
}

func TestResolveBundleRefVersionlessLegacyFailsClearly(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	if _, err := ResolveBundleRef(context.Background(), "xym/gemma4_e2b_it"); err == nil {
		t.Fatal("expected an error for an unresolvable versionless ref")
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
