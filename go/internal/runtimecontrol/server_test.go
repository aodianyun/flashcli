package runtimecontrol

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/lockfile"
)

type fakeAdapter struct {
	mu         sync.Mutex
	installed  bool
	active     bool
	startErr   error
	stopErr    error
	restartErr error
	logs       string
	logTail    int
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

func (f *fakeAdapter) Logs(_ context.Context, tail int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logTail = tail
	return f.logs, nil
}

func newHealthServer(healthy *atomic.Bool) *httptest.Server {
	return newHealthServerVersion(healthy, "")
}

func newHealthServerVersion(healthy *atomic.Bool, version string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if healthy.Load() {
			w.WriteHeader(http.StatusOK)
			if version != "" {
				_, _ = w.Write([]byte(`{"status":"ok","version":"` + version + `"}`))
			}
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

func TestRejectsCrossOriginRequests(t *testing.T) {
	ts := newTestServer(t, &fakeAdapter{}, nil)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/runtime/status", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/runtime/status", nil)
	req.Header.Set("Origin", "http://127.0.0.1:3000")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback origin status = %d", resp.StatusCode)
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

type fakeOperator struct {
	mu          sync.Mutex
	installs    int
	upgrades    int
	last        UpgradeRequest
	installErr  error
	upgradeErr  error
	onInstall   func()
	onUpgrade   func()
	progress    []Progress
	installDone bool
}

func (f *fakeOperator) Install(_ context.Context, report Reporter) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installs++
	if f.installErr != nil {
		return f.installErr
	}
	if report != nil {
		report(Progress{Phase: PhaseInstall, Percent: 40, Message: "installing"})
	}
	if f.onInstall != nil {
		f.onInstall()
	}
	f.installDone = true
	if report != nil {
		report(Progress{Phase: PhaseDone, Percent: 100})
	}
	return nil
}

func (f *fakeOperator) Upgrade(_ context.Context, req UpgradeRequest, report Reporter) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upgrades++
	f.last = req
	if f.upgradeErr != nil {
		return f.upgradeErr
	}
	if report != nil {
		report(Progress{Phase: PhaseDownload, Percent: 30, Version: req.Version})
		report(Progress{Phase: PhaseDone, Percent: 100, Version: req.Version})
	}
	if f.onUpgrade != nil {
		f.onUpgrade()
	}
	return nil
}

func (f *fakeOperator) snapshot() (int, int, UpgradeRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.installs, f.upgrades, f.last
}

func newTestServerWithOperator(t *testing.T, adapter Adapter, operator Operator, h *httptest.Server) *httptest.Server {
	t.Helper()
	apiURL := ""
	if h != nil {
		apiURL = h.URL
	}
	srv := New(Options{
		Adapter:       adapter,
		Operator:      operator,
		Service:       "flashserver",
		Version:       "1.0.13",
		MinCompatible: "1.0.10",
		APIURL:        apiURL,
		HealthTimeout: 2 * time.Second,
		PollInterval:  5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func postUpgrade(t *testing.T, ts *httptest.Server, body string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := http.Post(ts.URL+"/v1/runtime/upgrade", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestEnsureInstallsWhenMissing(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	adapter := &fakeAdapter{}
	op := &fakeOperator{onInstall: func() {
		adapter.mu.Lock()
		adapter.installed = true
		adapter.mu.Unlock()
	}}
	ts := newTestServerWithOperator(t, adapter, op, h)

	resp, err := http.Post(ts.URL+"/v1/runtime/ensure", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var st Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.State != StateReady {
		t.Fatalf("state = %s", st.State)
	}
	if installs, _, _ := op.snapshot(); installs != 1 {
		t.Fatalf("installs = %d", installs)
	}
}

func TestUpgradeSuccess(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	op := &fakeOperator{}
	ts := newTestServerWithOperator(t, adapter, op, h)

	resp, body := postUpgrade(t, ts, `{"version":"1.0.14"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	st, _ := body["state"].(string)
	if st != string(StateReady) {
		t.Fatalf("state = %v", body["state"])
	}
	_, upgrades, last := op.snapshot()
	if upgrades != 1 || last.Version != "1.0.14" || last.AllowDowngrade {
		t.Fatalf("upgrades=%d last=%+v", upgrades, last)
	}
}

type disconnectOperator struct {
	started chan struct{}
	release chan struct{}
	done    chan error
	once    sync.Once
}

func (o *disconnectOperator) Install(context.Context, Reporter) error { return nil }

func (o *disconnectOperator) Upgrade(ctx context.Context, _ UpgradeRequest, _ Reporter) error {
	o.once.Do(func() { close(o.started) })
	<-o.release
	o.done <- ctx.Err()
	return nil
}

func TestUpgradeSurvivesClientDisconnect(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	op := &disconnectOperator{
		started: make(chan struct{}),
		release: make(chan struct{}),
		done:    make(chan error, 1),
	}
	srv := New(Options{
		Adapter:          &fakeAdapter{installed: true, active: true},
		Operator:         op,
		Service:          "flashserver",
		Version:          "1.0.13",
		APIURL:           h.URL,
		HealthTimeout:    2 * time.Second,
		OperationTimeout: 10 * time.Second,
		PollInterval:     5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost,
		ts.URL+"/v1/runtime/upgrade", strings.NewReader(`{"version":"1.0.14"}`))
	req.Header.Set("Content-Type", "application/json")
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-op.started:
	case <-time.After(2 * time.Second):
		t.Fatal("upgrade did not start")
	}
	// Abandon the request while setup is running.
	cancel()
	close(op.release)
	select {
	case err := <-op.done:
		if err != nil {
			t.Fatalf("upgrade context was cancelled with the request: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upgrade did not finish")
	}
}

type blockingStartAdapter struct {
	fakeAdapter
	startedCh chan struct{}
	release   chan struct{}
	done      chan error
}

func (a *blockingStartAdapter) Start(ctx context.Context) error {
	close(a.startedCh)
	<-a.release
	if err := ctx.Err(); err != nil {
		a.done <- err
		return err
	}
	a.mu.Lock()
	a.started++
	a.active = true
	a.mu.Unlock()
	a.done <- nil
	return nil
}

func TestStartSurvivesClientDisconnect(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	adapter := &blockingStartAdapter{
		fakeAdapter: fakeAdapter{installed: true, active: false},
		startedCh:   make(chan struct{}),
		release:     make(chan struct{}),
		done:        make(chan error, 1),
	}
	srv := New(Options{
		Adapter:          adapter,
		Service:          "flashserver",
		Version:          "1.0.13",
		APIURL:           h.URL,
		HealthTimeout:    2 * time.Second,
		OperationTimeout: 10 * time.Second,
		PollInterval:     5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/runtime/start", nil)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-adapter.startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("start did not run")
	}
	cancel()
	close(adapter.release)
	select {
	case err := <-adapter.done:
		if err != nil {
			t.Fatalf("start context was cancelled with the request: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("start did not finish")
	}
}

func TestUpgradeRejectsDowngrade(t *testing.T) {
	h := newHealthServer(new(atomic.Bool))
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	op := &fakeOperator{}
	ts := newTestServerWithOperator(t, adapter, op, h)

	resp, body := postUpgrade(t, ts, `{"version":"1.0.9"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	code := body["error"].(map[string]any)["code"]
	if code != "DOWNGRADE_BLOCKED" {
		t.Fatalf("code = %v", code)
	}
	if _, upgrades, _ := op.snapshot(); upgrades != 0 {
		t.Fatalf("operator was called for a blocked downgrade")
	}
}

func TestUpgradeRejectsDowngradeFromRuntimeVersion(t *testing.T) {
	// setup upgrade does not replace the Agent, so the runtime can be newer
	// than the Agent build. The target must still not go below the running
	// runtime.
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServerVersion(&healthy, "1.0.14")
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	op := &fakeOperator{}
	ts := newTestServerWithOperator(t, adapter, op, h) // Agent 1.0.13

	resp, body := postUpgrade(t, ts, `{"version":"1.0.13"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	if code := body["error"].(map[string]any)["code"]; code != "DOWNGRADE_BLOCKED" {
		t.Fatalf("code = %v", code)
	}
	if _, upgrades, _ := op.snapshot(); upgrades != 0 {
		t.Fatalf("operator downgraded a 1.0.14 runtime to the Agent version")
	}
}

func TestUpgradeAllowsDowngradeWhenRequested(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	op := &fakeOperator{}
	ts := newTestServerWithOperator(t, adapter, op, h)

	resp, body := postUpgrade(t, ts, `{"version":"1.0.12","allow_downgrade":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	_, upgrades, last := op.snapshot()
	if upgrades != 1 || !last.AllowDowngrade {
		t.Fatalf("upgrades=%d last=%+v", upgrades, last)
	}
}

func TestUpgradeMinimumCompatible(t *testing.T) {
	h := newHealthServer(new(atomic.Bool))
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	op := &fakeOperator{}
	ts := newTestServerWithOperator(t, adapter, op, h)

	resp, _ := postUpgrade(t, ts, `{"version":"1.0.9","allow_downgrade":true}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if _, upgrades, _ := op.snapshot(); upgrades != 0 {
		t.Fatalf("operator was called below min_compatible")
	}
}

func TestUpgradeNotInstalled(t *testing.T) {
	ts := newTestServerWithOperator(t, &fakeAdapter{}, &fakeOperator{}, nil)
	resp, body := postUpgrade(t, ts, `{"version":"1.0.14"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	if body["error"].(map[string]any)["code"] != "NOT_INSTALLED" {
		t.Fatalf("body = %v", body)
	}
}

func TestUpgradeUnsupported(t *testing.T) {
	ts := newTestServerWithOperator(t, &fakeAdapter{installed: true}, nil, nil)
	resp, body := postUpgrade(t, ts, `{"version":"1.0.14"}`)
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	if body["error"].(map[string]any)["code"] != "UPGRADE_UNSUPPORTED" {
		t.Fatalf("body = %v", body)
	}
}

func TestUpgradeInvalidVersion(t *testing.T) {
	ts := newTestServerWithOperator(t, &fakeAdapter{installed: true}, &fakeOperator{}, nil)
	resp, body := postUpgrade(t, ts, `{"version":"bad version!"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
}

func readSSEEvent(t *testing.T, reader *bufio.Reader, want string) bool {
	t.Helper()
	for i := 0; i < 200; i++ {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(line) == "event: "+want {
			return true
		}
	}
	return false
}

func TestProgressEventsSSE(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	op := &fakeOperator{}
	srv := New(Options{
		Adapter:           adapter,
		Operator:          op,
		Service:           "flashserver",
		Version:           "1.0.13",
		APIURL:            h.URL,
		HealthTimeout:     2 * time.Second,
		PollInterval:      5 * time.Millisecond,
		HeartbeatInterval: time.Hour,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/runtime/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	if !readSSEEvent(t, reader, "status") {
		t.Fatal("no initial status event")
	}

	go func() {
		_, _ = http.Post(ts.URL+"/v1/runtime/upgrade", "application/json", strings.NewReader(`{"version":"1.0.14"}`))
	}()
	if !readSSEEvent(t, reader, "progress") {
		t.Fatal("no progress event")
	}
}

func TestHeartbeatEventSSE(t *testing.T) {
	srv := New(Options{
		Adapter:           &fakeAdapter{installed: true},
		Service:           "flashserver",
		HealthTimeout:     time.Second,
		PollInterval:      5 * time.Millisecond,
		HeartbeatInterval: 25 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/runtime/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	if !readSSEEvent(t, reader, "heartbeat") {
		t.Fatal("no heartbeat event")
	}
}

func TestIncompatibleRuntimeVersion(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServerVersion(&healthy, "1.0.5")
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	ts := newTestServerWithOperator(t, adapter, &fakeOperator{}, h)

	st := getStatus(t, ts)
	if st.State != StateIncompatible {
		t.Fatalf("state = %s", st.State)
	}
	if st.Compatible {
		t.Fatal("runtime should be incompatible")
	}
	if st.RuntimeVersion != "1.0.5" {
		t.Fatalf("runtime_version = %q", st.RuntimeVersion)
	}
}

func TestUpgradeRepairsIncompatibleRuntime(t *testing.T) {
	var version atomic.Value
	version.Store("1.0.5")
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"` + version.Load().(string) + `"}`))
	}))
	defer h.Close()
	adapter := &fakeAdapter{installed: true, active: true}
	op := &fakeOperator{onUpgrade: func() { version.Store("1.0.14") }}
	ts := newTestServerWithOperator(t, adapter, op, h)

	before := getStatus(t, ts)
	if before.State != StateIncompatible {
		t.Fatalf("initial state = %s", before.State)
	}
	resp, body := postUpgrade(t, ts, `{"version":"1.0.14"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	if _, upgrades, last := op.snapshot(); upgrades != 1 || last.Version != "1.0.14" {
		t.Fatalf("upgrades=%d last=%+v", upgrades, last)
	}
	if state := getStatus(t, ts).State; state != StateReady {
		t.Fatalf("state after upgrade = %s", state)
	}
}

func TestCrossProcessLockBusy(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	path := filepath.Join(t.TempDir(), "runtime.lock")

	block := make(chan struct{})
	started := make(chan struct{})
	opA := &blockingOperator{started: started, release: block}
	srvA := New(Options{
		Adapter:       &fakeAdapter{installed: true, active: true},
		Operator:      opA,
		Service:       "flashserver",
		Version:       "1.0.13",
		APIURL:        h.URL,
		HealthTimeout: time.Second,
		PollInterval:  5 * time.Millisecond,
		LockPath:      path,
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = srvA.upgrade(context.Background(), UpgradeRequest{Version: "1.0.14"})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first upgrade did not start")
	}

	srvB := New(Options{
		Adapter:       &fakeAdapter{installed: true, active: true},
		Operator:      &fakeOperator{},
		Service:       "flashserver",
		Version:       "1.0.13",
		APIURL:        h.URL,
		HealthTimeout: time.Second,
		PollInterval:  5 * time.Millisecond,
		LockPath:      path,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := srvB.upgrade(ctx, UpgradeRequest{Version: "1.0.14"}); !errors.Is(err, lockfile.ErrBusy) {
		t.Fatalf("second upgrade err = %v, want ErrBusy", err)
	}
	close(block)
	<-done
}

type blockingOperator struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingOperator) Install(context.Context, Reporter) error { return nil }

func (b *blockingOperator) Upgrade(ctx context.Context, _ UpgradeRequest, _ Reporter) error {
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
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
	var payload struct {
		Status Status `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Status.State != StateFailed || payload.Status.Error != "boom" {
		t.Fatalf("status = %+v, want failed/boom", payload.Status)
	}
}

func TestUpgradeRebootRequired(t *testing.T) {
	h := newHealthServer(new(atomic.Bool))
	defer h.Close()
	adapter := &fakeAdapter{installed: true}
	op := &fakeOperator{upgradeErr: ErrRebootRequired}
	ts := newTestServerWithOperator(t, adapter, op, h)

	resp, body := postUpgrade(t, ts, `{"version":"1.0.14"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	if code := body["error"].(map[string]any)["code"]; code != "REBOOT_REQUIRED" {
		t.Fatalf("code = %v", code)
	}
	st, _ := body["status"].(map[string]any)
	if st["state"] != string(StateRebootRequired) || st["reboot_required"] != true {
		t.Fatalf("status = %v", st)
	}
	// The marker is sticky until the runtime becomes healthy.
	after := getStatus(t, ts)
	if after.State != StateRebootRequired || !after.RebootRequired {
		t.Fatalf("after status = %+v", after)
	}
}

func TestLogsEndpoint(t *testing.T) {
	adapter := &fakeAdapter{installed: true, active: true, logs: "line1\nline2\n"}
	ts := newTestServer(t, adapter, nil)

	resp, err := http.Get(ts.URL + "/v1/runtime/logs")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["logs"] != "line1\nline2\n" || body["tail"].(float64) != 200 {
		t.Fatalf("body = %v", body)
	}
	if adapter.logTail != 200 {
		t.Fatalf("adapter tail = %d", adapter.logTail)
	}

	cases := map[string]int{"0": 200, "-5": 200, "10": 10, "99999": 5000}
	for query, want := range cases {
		getResp, err := http.Get(ts.URL + "/v1/runtime/logs?tail=" + query)
		if err != nil {
			t.Fatal(err)
		}
		getResp.Body.Close()
		if adapter.logTail != want {
			t.Fatalf("tail=%s -> adapter %d, want %d", query, adapter.logTail, want)
		}
	}
}

func TestAuthAcceptsBearerAndRejectsBadToken(t *testing.T) {
	adapter := &fakeAdapter{installed: true, active: true}
	srv := New(Options{
		Adapter: adapter,
		Service: "flashserver",
		Version: "1.0.13",
		Token:   "secret",
		APIURL:  "",
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	do := func(token, origin string) int {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/runtime/status", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := do("secret", ""); got != http.StatusOK {
		t.Fatalf("Bearer token status = %d", got)
	}
	if got := do("wrong", ""); got != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", got)
	}
	if got := do("secret", "https://evil.example"); got != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d", got)
	}
}

func TestAlternateLoopbackURL(t *testing.T) {
	got := alternateLoopbackURL("http://127.0.0.1:8790/health")
	if got != "http://[::1]:8790/health" {
		t.Fatalf("alternate = %q", got)
	}
	if got := alternateLoopbackURL("http://example.com:8790/health"); got != "" {
		t.Fatalf("non-loopback alternate = %q", got)
	}
}

func TestHealthSendsConfiguredAPIToken(t *testing.T) {
	var got string
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Flashcli-Token")
		if got != "api-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","version":"1.0.14"}`))
	}))
	defer h.Close()

	srv := New(Options{
		Adapter:       &fakeAdapter{installed: true, active: true},
		Service:       "flashserver",
		Version:       "1.0.13",
		APIURL:        h.URL,
		APIToken:      "api-secret",
		HealthTimeout: 2 * time.Second,
		PollInterval:  5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/v1/runtime/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var st Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if !st.Health || st.RuntimeVersion != "1.0.14" {
		t.Fatalf("status = %+v (health header was %q)", st, got)
	}
}

type blockingInstallOperator struct {
	fakeOperator
	started chan struct{}
	release chan struct{}
	done    chan error
}

func (o *blockingInstallOperator) Install(ctx context.Context, _ Reporter) error {
	close(o.started)
	<-o.release
	o.done <- ctx.Err()
	return nil
}

func TestEnsureSurvivesClientDisconnect(t *testing.T) {
	op := &blockingInstallOperator{
		started: make(chan struct{}),
		release: make(chan struct{}),
		done:    make(chan error, 1),
	}
	srv := New(Options{
		Adapter:          &fakeAdapter{installed: false},
		Operator:         op,
		Service:          "flashserver",
		Version:          "1.0.13",
		HealthTimeout:    2 * time.Second,
		OperationTimeout: 10 * time.Second,
		PollInterval:     5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/runtime/ensure", nil)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-op.started:
	case <-time.After(2 * time.Second):
		t.Fatal("ensure did not start")
	}
	cancel()
	close(op.release)
	select {
	case err := <-op.done:
		if err != nil {
			t.Fatalf("ensure context was cancelled with the request: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ensure did not finish")
	}
}

type blockingStopAdapter struct {
	fakeAdapter
	startedCh chan struct{}
	release   chan struct{}
	done      chan error
}

func (a *blockingStopAdapter) Stop(ctx context.Context) error {
	close(a.startedCh)
	<-a.release
	if err := ctx.Err(); err != nil {
		a.done <- err
		return err
	}
	a.mu.Lock()
	a.stopped++
	a.active = false
	a.mu.Unlock()
	a.done <- nil
	return nil
}

func TestStopSurvivesClientDisconnect(t *testing.T) {
	adapter := &blockingStopAdapter{
		fakeAdapter: fakeAdapter{installed: true, active: true},
		startedCh:   make(chan struct{}),
		release:     make(chan struct{}),
		done:        make(chan error, 1),
	}
	srv := New(Options{
		Adapter:          adapter,
		Service:          "flashserver",
		Version:          "1.0.13",
		OperationTimeout: 10 * time.Second,
		PollInterval:     5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/runtime/stop", nil)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-adapter.startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not run")
	}
	cancel()
	close(adapter.release)
	select {
	case err := <-adapter.done:
		if err != nil {
			t.Fatalf("stop context was cancelled with the request: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not finish")
	}
}

func TestStartRejectsIncompatibleRuntime(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServerVersion(&healthy, "1.0.9")
	defer h.Close()
	srv := New(Options{
		Adapter:       &fakeAdapter{installed: true, active: true},
		Service:       "flashserver",
		Version:       "1.0.13",
		MinCompatible: "1.0.10",
		APIURL:        h.URL,
		HealthTimeout: 2 * time.Second,
		PollInterval:  5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/v1/runtime/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	code := body["error"].(map[string]any)["code"]
	if code != "INCOMPATIBLE" {
		t.Fatalf("code = %v", code)
	}
}

func TestLockWaitMapsToTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.lock")
	held, err := lockfile.Acquire(context.Background(), path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	srv := New(Options{
		Adapter:          &fakeAdapter{installed: true, active: true},
		Service:          "flashserver",
		Version:          "1.0.13",
		LockPath:         path,
		OperationTimeout: 50 * time.Millisecond,
		HealthTimeout:    time.Second,
		PollInterval:     5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/v1/runtime/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	if code := body["error"].(map[string]any)["code"]; code != "TIMEOUT" {
		t.Fatalf("code = %v", code)
	}
}

func TestReporterClampsAndMarksFailure(t *testing.T) {
	srv := New(Options{Adapter: &fakeAdapter{}, Service: "flashserver", Version: "1.0.13"})
	report := srv.reporter(StateUpgrading)
	report(Progress{Percent: -5, Phase: PhaseDownload})
	if st, _ := srv.snapshot(); st.Progress.Percent != 0 {
		t.Fatalf("negative percent = %d", st.Progress.Percent)
	}
	report(Progress{Percent: 150, Phase: PhaseInstall})
	if st, _ := srv.snapshot(); st.Progress.Percent != 100 {
		t.Fatalf("high percent = %d", st.Progress.Percent)
	}
	report(Progress{Phase: PhaseFailed, Message: "boom"})
	st, _ := srv.snapshot()
	if st.State != StateFailed || st.Error != "boom" {
		t.Fatalf("state = %+v", st)
	}
}

type blockingRestartAdapter struct {
	fakeAdapter
	startedCh chan struct{}
	release   chan struct{}
	done      chan error
}

func (a *blockingRestartAdapter) Restart(ctx context.Context) error {
	close(a.startedCh)
	<-a.release
	if err := ctx.Err(); err != nil {
		a.done <- err
		return err
	}
	a.mu.Lock()
	a.restarted++
	a.active = true
	a.mu.Unlock()
	a.done <- nil
	return nil
}

func TestRestartSurvivesClientDisconnect(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	h := newHealthServer(&healthy)
	defer h.Close()
	adapter := &blockingRestartAdapter{
		fakeAdapter: fakeAdapter{installed: true, active: true},
		startedCh:   make(chan struct{}),
		release:     make(chan struct{}),
		done:        make(chan error, 1),
	}
	srv := New(Options{
		Adapter:          adapter,
		Service:          "flashserver",
		Version:          "1.0.13",
		APIURL:           h.URL,
		HealthTimeout:    2 * time.Second,
		OperationTimeout: 10 * time.Second,
		PollInterval:     5 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/runtime/restart", nil)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-adapter.startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("restart did not run")
	}
	cancel()
	close(adapter.release)
	select {
	case err := <-adapter.done:
		if err != nil {
			t.Fatalf("restart context was cancelled with the request: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("restart did not finish")
	}
}
