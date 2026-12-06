package apps

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestResolveCachesPerDevice(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"code":0,"data":{"name":"gemma","version":"1.0.1","organization":{"name":"xym"}}}`)
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	svc := New(t.TempDir())
	svc.DeviceID = func(context.Context) string { return "flc_test_device" }
	first, err := svc.Resolve(context.Background(), "google/gemma:1.0.1")
	if err != nil || first != "xym/gemma:1.0.1" {
		t.Fatalf("first resolve = %q, %v", first, err)
	}
	second, err := svc.Resolve(context.Background(), "google/gemma:1.0.1")
	if err != nil || second != first {
		t.Fatalf("second resolve = %q, %v", second, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("catalog calls = %d, want 1 (cache hit)", got)
	}

	svc.DeviceID = func(context.Context) string { return "flc_other_device" }
	if _, err := svc.Resolve(context.Background(), "google/gemma:1.0.1"); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("catalog calls after device change = %d, want 2", got)
	}
}
