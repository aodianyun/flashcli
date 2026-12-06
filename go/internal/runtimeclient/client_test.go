package runtimeclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestEventsStream(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Flashcli-Token") != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`event: status
data: {"type":"status","status":{"state":"ready"}}

event: progress
data: {"type":"progress","progress":{"phase":"downloading","percent":30}}

event: heartbeat
data: {"type":"heartbeat"}

`))
	}))
	defer ts.Close()

	client := &Client{BaseURL: ts.URL, Token: "secret"}
	var got []Event
	if err := client.Events(context.Background(), func(e Event) error {
		got = append(got, e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("events = %+v", got)
	}
	if got[0].Type != "status" || got[0].Status == nil || got[0].Status.State != "ready" {
		t.Fatalf("status event = %+v", got[0])
	}
	if got[1].Type != "progress" || got[1].Progress == nil || got[1].Progress.Percent != 30 {
		t.Fatalf("progress event = %+v", got[1])
	}
	if got[2].Type != "heartbeat" {
		t.Fatalf("heartbeat event = %+v", got[2])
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

func TestHTTPErrorIncludesStatusAndBody(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"BUSY","message":"already running"}}`))
	}))
	defer ts.Close()
	client := &Client{BaseURL: ts.URL}
	if _, err := client.Status(context.Background()); err == nil {
		t.Fatal("expected an error")
	} else if !strings.Contains(err.Error(), "HTTP 409") || !strings.Contains(err.Error(), "BUSY") {
		t.Fatalf("error = %v", err)
	}
}

func TestEventsHandlerErrorStopsStream(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: status\ndata: {\"type\":\"status\",\"status\":{\"state\":\"ready\"}}\n\n"))
	}))
	defer ts.Close()
	stop := errors.New("stop")
	client := &Client{BaseURL: ts.URL}
	if err := client.Events(context.Background(), func(Event) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("err = %v, want handler error", err)
	}
}

func TestEventsMalformedPayload(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: status\ndata: not-json\n\n"))
	}))
	defer ts.Close()
	client := &Client{BaseURL: ts.URL}
	if err := client.Events(context.Background(), func(Event) error { return nil }); err == nil {
		t.Fatal("expected a decode error")
	}
}

func TestLogsDefaultsTail(t *testing.T) {
	var gotTail string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTail = r.URL.Query().Get("tail")
		_, _ = w.Write([]byte(`{"logs":"ok"}`))
	}))
	defer ts.Close()
	client := &Client{BaseURL: ts.URL}
	if _, err := client.Logs(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if gotTail != "200" {
		t.Fatalf("tail = %q", gotTail)
	}
}

func TestEventStreamHasNoOverallTimeout(t *testing.T) {
	client := &Client{}
	if got := client.streamClient().Timeout; got != 0 {
		t.Fatalf("stream timeout = %v, want no overall timeout", got)
	}
	if got := client.client().Timeout; got == 0 {
		t.Fatal("the request client should keep its bounded timeout")
	}
}

func TestEventsOutlivesRequestTimeout(t *testing.T) {
	old := requestTimeout
	requestTimeout = 50 * time.Millisecond
	t.Cleanup(func() { requestTimeout = old })

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "event: status\ndata: {\"type\":\"status\",\"status\":{\"schema\":1,\"state\":\"ready\"}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		// The overall client timeout would fire here if Events used client().
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(w, "event: status\ndata: {\"type\":\"status\",\"status\":{\"schema\":1,\"state\":\"stopped\"}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer ts.Close()

	var states []string
	err := (&Client{BaseURL: ts.URL}).Events(context.Background(), func(ev Event) error {
		if ev.Status != nil {
			states = append(states, ev.Status.State)
		}
		if len(states) == 2 {
			return errStopEvents
		}
		return nil
	})
	if !errors.Is(err, errStopEvents) {
		t.Fatalf("Events error = %v", err)
	}
	if len(states) != 2 || states[0] != "ready" || states[1] != "stopped" {
		t.Fatalf("events = %v", states)
	}
}

var errStopEvents = errors.New("stop")
