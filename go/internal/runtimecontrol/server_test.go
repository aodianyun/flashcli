package runtimecontrol

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeAdapter struct {
	mu         sync.Mutex
	installed  bool
	active     bool
	startErr   error
	stopErr    error
	restartErr error
	logs       string
	started    int
	stopped    int
	restarted  int
}

func (f *fakeAdapter) Installed(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.installed, nil
}

func (f *fakeAdapter) Active(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active, nil
}

func (f *fakeAdapter) Start(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started++
	if f.startErr != nil {
		return f.startErr
	}
	f.active = true
	return nil
}

func (f *fakeAdapter) Stop(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped++
	if f.stopErr != nil {
		return f.stopErr
	}
	f.active = false
	return nil
}

func (f *fakeAdapter) Restart(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restarted++
	if f.restartErr != nil {
		return f.restartErr
	}
	f.active = true
	return nil
}

func (f *fakeAdapter) Logs(context.Context, int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logs, nil
}

func newHealthServer(healthy *atomic.Bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if healthy.Load() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
}

func newTestServer(t *testing.T, adapter Adapter, h *httptest.Server) *httptest.Server {
	t.Helper()
	apiURL := ""
	if h != nil {
		apiURL = h.URL
	}
	srv := New(Options{
		Adapter:       adapter,
		Service:       "flashserver",
		Version:       "test",
		APIURL:        apiURL,
		HealthTimeout: 2 * time.Second,
		PollInterval:  5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func getStatus(t *testing.T, ts *httptest.Server) Status {
	t.Helper()
	resp, err := http.Get(ts.URL + "/v1/runtime/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var st Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStatusStates(t *testing.T) {
	cases := []struct {
		name      string
		installed bool
		active    bool
		healthy   bool
		want      State
	}{
		{name: "absent", want: StateAbsent},
		{name: "stopped", installed: true, want: StateStopped},
		{name: "starting", installed: true, active: true, want: StateStarting},
		{name: "ready", installed: true, active: true, healthy: true, want: StateReady},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var healthy atomic.Bool
			healthy.Store(tc.healthy)
			h := newHealthServer(&healthy)
			defer h.Close()
			adapter := &fakeAdapter{installed: tc.installed, active: tc.active}
			ts := newTestServer(t, adapter, h)
			if got := getStatus(t, ts).State; got != tc.want {
				t.Fatalf("state = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestStartStopRestart(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	adapter := &fakeAdapter{installed: true}
	ts := newTestServer(t, adapter, h)

	post := func(path string) Status {
		t.Helper()
		resp, err := http.Post(ts.URL+path, "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, resp.StatusCode)
		}
		var st Status
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}

	if st := post("/v1/runtime/start"); st.State != StateReady {
		t.Fatalf("start state = %s", st.State)
	}
	if st := post("/v1/runtime/stop"); st.State != StateStopped {
		t.Fatalf("stop state = %s", st.State)
	}
	if st := post("/v1/runtime/restart"); st.State != StateReady {
		t.Fatalf("restart state = %s", st.State)
	}
	adapter.mu.Lock()
	defer adapter.mu.Unlock()
	if adapter.started == 0 || adapter.stopped == 0 || adapter.restarted == 0 {
		t.Fatalf("calls: start=%d stop=%d restart=%d", adapter.started, adapter.stopped, adapter.restarted)
	}
}

func TestEnsureNotInstalled(t *testing.T) {
	ts := newTestServer(t, &fakeAdapter{}, nil)
	resp, err := http.Post(ts.URL+"/v1/runtime/ensure", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct {
		Error APIError `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "NOT_INSTALLED" {
		t.Fatalf("code = %q", body.Error.Code)
	}
}

func TestAuth(t *testing.T) {
	adapter := &fakeAdapter{}
	srv := New(Options{Adapter: adapter, Service: "flashserver", Token: "secret"})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/v1/runtime/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", resp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/runtime/status", nil)
	req.Header.Set("X-Flashcli-Token", "secret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated status = %d", resp.StatusCode)
	}
}

func TestEventsSSE(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	ts := newTestServer(t, adapter, h)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/runtime/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("content-type = %q", got)
	}
	reader := bufio.NewReader(resp.Body)
	var sawStatus bool
	for i := 0; i < 10; i++ {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "event: status") {
			sawStatus = true
			break
		}
	}
	if !sawStatus {
		t.Fatal("did not receive status event")
	}
}

func TestOperationErrors(t *testing.T) {
	h := newHealthServer(new(atomic.Bool))
	defer h.Close()
	adapter := &fakeAdapter{installed: true, startErr: errors.New("boom")}
	ts := newTestServer(t, adapter, h)
	resp, err := http.Post(ts.URL+"/v1/runtime/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
