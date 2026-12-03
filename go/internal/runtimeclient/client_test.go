package runtimeclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func newTestAgent(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	status := Status{Schema: 1, State: "ready", Version: "test", APIURL: "http://127.0.0.1:8790", Service: "flashserver", ServiceInstalled: true, ServiceActive: true, Health: true}
	write := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(status)
	}
	mux.HandleFunc("/v1/runtime/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Flashcli-Token") != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		write(w)
	})
	for _, path := range []string{"/v1/runtime/ensure", "/v1/runtime/start", "/v1/runtime/stop", "/v1/runtime/restart", "/v1/runtime/upgrade"} {
		p := path
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			write(w)
		})
	}
	mux.HandleFunc("/v1/runtime/logs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"logs":"line1\nline2\n"}`))
	})
	return httptest.NewServer(mux)
}

func TestDiscoverAndOperations(t *testing.T) {
	ts := newTestAgent(t)
	defer ts.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "control.json")
	body, _ := json.Marshal(Endpoint{Schema: 1, URL: ts.URL, Token: "secret", PID: os.Getpid()})
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := Discover(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := client.Status(ctx)
	if err != nil || st.State != "ready" {
		t.Fatalf("status = %+v, err = %v", st, err)
	}
	if _, err := client.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Upgrade(ctx, UpgradeRequest{Version: "1.0.14", AllowDowngrade: true}); err != nil {
		t.Fatal(err)
	}
	logs, err := client.Logs(ctx, 2)
	if err != nil || logs == "" {
		t.Fatalf("logs = %q, err = %v", logs, err)
	}
}

func TestDiscoverRejectsIncompleteEndpoint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "control.json")
	if err := os.WriteFile(path, []byte(`{"control_url":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Discover(path); err == nil {
		t.Fatal("expected an error")
	}
}
