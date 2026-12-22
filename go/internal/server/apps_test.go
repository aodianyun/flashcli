package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/apps"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
)

const appManifestFixture = `{
  "format": "flashcli-application",
  "app_format_version": 1,
  "protocol_version": 1,
  "name": "demo",
  "version": "1.0.0",
  "display_name": "Demo",
  "supported": {"os": ["linux", "windows"], "arch": ["x86_64", "arm64"]},
  "install": {"commands": {"linux": "echo install-ok", "windows": "echo install-ok"}},
  "model": {"bundles": [{"bundle": "a/one:1", "default": true, "serve": {"options": {}}}]},
  "config": []
}`

const appManifestWindowsFixture = `{
  "format": "flashcli-application",
  "app_format_version": 1,
  "protocol_version": 1,
  "name": "demo",
  "version": "1.0.0",
  "display_name": "Demo",
  "supported": {"os": ["windows"], "arch": ["x86_64"]},
  "install": {"commands": {"windows": "echo should-not-run"}},
  "model": {"bundles": [{"bundle": "a/one:1", "default": true, "serve": {"options": {}}}]},
  "config": []
}`

const appManifestLinuxFixture = `{
  "format": "flashcli-application",
  "app_format_version": 1,
  "protocol_version": 1,
  "name": "demo",
  "version": "1.0.0",
  "display_name": "Demo",
  "supported": {"os": ["linux"], "arch": ["x86_64", "arm64"]},
  "install": {"commands": {"linux": "echo should-not-run"}},
  "model": {"bundles": [{"bundle": "a/one:1", "default": true, "serve": {"options": {}}}]},
  "config": []
}`

type appFakeProc struct {
	ref      string
	endpoint string
	pid      int
	stopped  bool
}

func (p *appFakeProc) Ref() string                   { return p.ref }
func (p *appFakeProc) Endpoint() string              { return p.endpoint }
func (p *appFakeProc) PID() int                      { return p.pid }
func (p *appFakeProc) Healthy(context.Context) error { return nil }
func (p *appFakeProc) Running() bool                 { return !p.stopped }
func (p *appFakeProc) LastLog() string               { return "" }
func (p *appFakeProc) Stop(context.Context) error    { p.stopped = true; return nil }

type appFakeLauncher struct {
	procs []*appFakeProc
	next  int
}

func (l *appFakeLauncher) StartWithOptions(_ context.Context, ref string, opts modelrun.LoadOptions) (modelrun.ServeProcess, error) {
	l.next++
	p := &appFakeProc{ref: ref, endpoint: fmt.Sprintf("http://127.0.0.1:%d", 21000+l.next), pid: 3000 + l.next}
	l.procs = append(l.procs, p)
	return p, nil
}

func newAppTestServer(t *testing.T) (*Server, *httptest.Server, *appFakeLauncher) {
	return newAppTestServerManifest(t, appManifestFixture)
}

func newAppTestServerManifest(t *testing.T, manifest string) (*Server, *httptest.Server, *appFakeLauncher) {
	return newAppTestServerManifestHost(t, manifest, "", "")
}

func newAppTestServerManifestHost(t *testing.T, manifest, hostOS, hostArch string) (*Server, *httptest.Server, *appFakeLauncher) {
	t.Helper()
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/apps":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"list": []map[string]any{{
						"id": 1, "name": "demo", "display_name": "Demo", "domain": "通用Agent",
						"version": "1.0.0", "user": map[string]string{"username": "xueyueming"},
						"supported_os": []string{"linux", "windows"}, "supported_arch": []string{"x86_64", "arm64"},
						"model_bundles": []map[string]any{{"bundle": "a/one:1", "is_default": true}},
					}},
					"total": 1, "page": 1, "page_size": 20,
				},
			})
		case "/api/v1/apps/demo":
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":` + manifest + `}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(hub.Close)
	t.Setenv("FLASHCLI_FLASHHUB_API", hub.URL+"/api/v1/repos")
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)

	launcher := &appFakeLauncher{}
	svc := apps.New(home)
	svc.HostOS = hostOS
	svc.HostArch = hostArch
	// Tests exercise app lifecycle offline; model refs are already concrete.
	svc.Resolve = func(_ context.Context, ref string) (string, error) { return ref, nil }
	svc.Prepare = func(context.Context, string, string) error { return nil }
	svc.Fetch = func(ctx context.Context, ref flashhub.AppRef) ([]byte, error) {
		return []byte(manifest), nil
	}

	s := &Server{Source: fakeSource{}, Jobs: NewJobManager(), AppService: func() *apps.Service { return svc }}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts, launcher
}

func appRequest(t *testing.T, method, url string, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// waitJob blocks until the job reaches done/failed and returns it as-is.
func waitJob(t *testing.T, s *Server, id string) *Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if job, ok := s.Jobs.Get(id); ok {
			job.mu.Lock()
			state := job.State
			job.mu.Unlock()
			if state == "done" || state == "failed" || state == "canceled" {
				return job
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("job did not finish")
	return nil
}

func waitJobDone(t *testing.T, s *Server, id string) *Job {
	t.Helper()
	job := waitJob(t, s, id)
	if job.State != "done" {
		t.Fatalf("job failed: %s", job.Error)
	}
	return job
}

func appState(t *testing.T, svc *apps.Service, key string) apps.AppState {
	t.Helper()
	st, ok, err := svc.Registry.Get(key)
	if err != nil || !ok {
		t.Fatalf("app %s state: ok=%v err=%v", key, ok, err)
	}
	return st
}

// The desktop client is the platform that owns the application: a Windows-only
// app must install from Windows even though the daemon runs in WSL.
func TestAppInstallUsesClientPlatform(t *testing.T) {
	s, ts, _ := newAppTestServerManifest(t, appManifestWindowsFixture)
	status, body := appRequest(t, http.MethodPost, ts.URL+"/api/v1/apps/demo/install",
		`{"version":"1.0.0","install_command":"client","client_os":"windows","client_arch":"x86_64","start":false}`)
	if status != http.StatusAccepted {
		t.Fatalf("install = %d %v", status, body)
	}
	job := waitJobDone(t, s, fmt.Sprint(body["job_id"]))
	for _, ev := range job.Events {
		if strings.HasPrefix(ev.Message, "$ ") {
			t.Fatalf("daemon ran a client-handled command: %v", ev.Message)
		}
	}
	st := appState(t, s.appService(), "demo:1.0.0")
	if !st.Install.Executed || st.Install.Skipped {
		t.Fatalf("install state = %+v", st.Install)
	}
	if st.Install.Command != "echo should-not-run" {
		t.Fatalf("recorded command = %q", st.Install.Command)
	}
	if st.State != "prepared" || len(st.Models) != 1 || !st.Models[0].Prepared {
		t.Fatalf("install did not prepare the models: %+v", st)
	}
}

// Without a client platform the daemon keeps its own OS and rejects an app
// that cannot run there instead of silently installing something unusable.
func TestAppInstallDaemonPlatformRejectsOtherOS(t *testing.T) {
	for _, tc := range []struct {
		name, fixture, hostOS, hostArch string
	}{
		{"windows rejects linux app", appManifestLinuxFixture, "windows", "amd64"},
		{"linux rejects windows app", appManifestWindowsFixture, "linux", "amd64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ts, _ := newAppTestServerManifestHost(t, tc.fixture, tc.hostOS, tc.hostArch)
			status, body := appRequest(t, http.MethodPost, ts.URL+"/api/v1/apps/demo/install",
				`{"version":"1.0.0","install_command":"skip"}`)
			if status != http.StatusAccepted {
				t.Fatalf("install = %d %v", status, body)
			}
			job := waitJob(t, s, fmt.Sprint(body["job_id"]))
			want := "does not support " + tc.hostOS + "/" + tc.hostArch
			if job.State != "failed" || !strings.Contains(job.Error, want) {
				t.Fatalf("job = %s %s", job.State, job.Error)
			}
		})
	}
}

func TestAppInstallRequiresScriptDecision(t *testing.T) {
	s, ts, _ := newAppTestServer(t)
	status, body := appRequest(t, http.MethodPost, ts.URL+"/api/v1/apps/demo/install", `{"version":"1.0.0"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("install without decision = %d %v", status, body)
	}
	if !strings.Contains(fmt.Sprint(body["error"]), "install_command") {
		t.Fatalf("error does not explain the decision: %v", body)
	}
	if _, ok := s.Jobs.Get("app-install-1"); ok {
		t.Fatal("rejected install still started a job")
	}
}

func TestAppInstallSkipDoesNotRunScript(t *testing.T) {
	s, ts, _ := newAppTestServer(t)
	status, body := appRequest(t, http.MethodPost, ts.URL+"/api/v1/apps/demo/install",
		`{"version":"1.0.0","install_command":"skip","start":false}`)
	if status != http.StatusAccepted {
		t.Fatalf("install = %d %v", status, body)
	}
	job := waitJobDone(t, s, fmt.Sprint(body["job_id"]))
	declined := false
	for _, ev := range job.Events {
		if strings.HasPrefix(ev.Message, "$ ") {
			t.Fatalf("skipped install ran the command: %v", ev.Message)
		}
		if strings.Contains(ev.Message, "declined") {
			declined = true
		}
	}
	if !declined {
		t.Fatalf("skip install did not report the decision: %+v", job.Events)
	}
	st := appState(t, s.appService(), "demo:1.0.0")
	if st.Install.Executed || !st.Install.Skipped {
		t.Fatalf("skip state = %+v", st.Install)
	}
	if len(st.Models) != 1 || !st.Models[0].Prepared {
		t.Fatalf("skip install did not prepare models: %+v", st.Models)
	}
}

func TestAppInstallRunsConfirmedScript(t *testing.T) {
	s, ts, launcher := newAppTestServer(t)
	status, body := appRequest(t, http.MethodPost, ts.URL+"/api/v1/apps/demo/install",
		`{"version":"1.0.0","install_command":"run"}`)
	if status != http.StatusAccepted {
		t.Fatalf("install = %d %v", status, body)
	}
	job := waitJobDone(t, s, fmt.Sprint(body["job_id"]))
	ran := false
	for _, ev := range job.Events {
		if strings.HasPrefix(ev.Message, "$ ") {
			ran = true
		}
	}
	if !ran {
		t.Fatalf("confirmed install did not run the command: %+v", job.Events)
	}
	st := appState(t, s.appService(), "demo:1.0.0")
	if !st.Install.Executed || st.Install.Skipped {
		t.Fatalf("run state = %+v", st.Install)
	}
	if st.State != "prepared" || len(st.Models) != 1 || st.Models[0].Endpoint != "" {
		t.Fatalf("install state = %+v", st)
	}
	if len(launcher.procs) != 0 {
		t.Fatalf("install started %d models", len(launcher.procs))
	}
}

func TestAppUninstallPurgeClearsPreloadState(t *testing.T) {
	s, ts, _ := newAppTestServer(t)
	status, body := appRequest(t, http.MethodPost, ts.URL+"/api/v1/apps/demo/prepare", `{"version":"1.0.0"}`)
	if status != 202 {
		t.Fatalf("prepare = %d %v", status, body)
	}
	id, _ := body["job_id"].(string)
	deadline := time.Now().Add(5 * time.Second)
	for {
		job, ok := s.Jobs.Get(id)
		if ok {
			job.mu.Lock()
			state := job.State
			job.mu.Unlock()
			if state == "done" {
				break
			}
			if state == "failed" {
				t.Fatal("prepare job failed")
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("prepare job did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}

	const ref = "a/one:1"
	s.preloads().setState(ref, preloadReady, "")
	status, body = appRequest(t, http.MethodDelete, ts.URL+"/api/v1/apps/demo?version=1.0.0&purge_models=1", "")
	if status != 200 {
		t.Fatalf("uninstall = %d %v", status, body)
	}
	if got := s.preloads().state(ref); got != preloadAbsent {
		t.Fatalf("preload state after purge = %q, want absent", got)
	}
}

// A colon version in the manifest path must resolve local state for that exact
// version, not whatever version was installed most recently.
func TestAppManifestColonVersionUsesRequestedLocalState(t *testing.T) {
	s, ts, _ := newAppTestServer(t)
	svc := s.appService()
	if err := svc.Registry.Update(func(m map[string]apps.AppState) error {
		m["demo:1.0.0"] = apps.AppState{Key: "demo:1.0.0", Version: "1.0.0", State: apps.StateReady, UpdatedAt: "2026-01-01T00:00:00Z"}
		m["demo:2.0.0"] = apps.AppState{Key: "demo:2.0.0", Version: "2.0.0", State: apps.StateReady, UpdatedAt: "2026-02-01T00:00:00Z"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	status, body := appRequest(t, http.MethodGet, ts.URL+"/api/v1/apps/demo:1.0.0", "")
	if status != http.StatusOK {
		t.Fatalf("manifest = %d %v", status, body)
	}
	local, _ := body["local"].(map[string]any)
	if local["version"] != "1.0.0" {
		t.Fatalf("local state = %v, want version 1.0.0", local)
	}
}

func TestAppEndpointsLifecycle(t *testing.T) {
	s, ts, launcher := newAppTestServer(t)
	base := ts.URL

	status, body := appRequest(t, http.MethodGet, base+"/api/v1/apps?page=1", "")
	if status != 200 || len(body["apps"].([]any)) != 1 {
		t.Fatalf("list = %d %v", status, body)
	}

	status, body = appRequest(t, http.MethodGet, base+"/api/v1/apps/demo", "")
	if status != 200 || body["manifest"] == nil {
		t.Fatalf("manifest = %d %v", status, body)
	}

	status, body = appRequest(t, http.MethodPost, base+"/api/v1/apps/demo/prepare", `{"version":"1.0.0"}`)
	if status != 202 {
		t.Fatalf("prepare = %d %v", status, body)
	}
	id, _ := body["job_id"].(string)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if job, ok := s.Jobs.Get(id); ok {
			job.mu.Lock()
			state := job.State
			job.mu.Unlock()
			if state == "done" {
				break
			}
			if state == "failed" {
				t.Fatalf("prepare job failed")
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("prepare job did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}

	status, body = appRequest(t, http.MethodGet, base+"/api/v1/apps/installed", "")
	if status != 200 || body["apps"].(map[string]any)["demo:1.0.0"] == nil {
		t.Fatalf("installed = %d %v", status, body)
	}

	status, body = appRequest(t, http.MethodPost, base+"/api/v1/apps/demo/setup?version=1.0.0", "")
	if status != 200 || body["state"] != "ready" {
		t.Fatalf("setup = %d %v", status, body)
	}
	conn, _ := body["connection"].(map[string]any)
	if conn == nil || !strings.HasSuffix(conn["base_url"].(string), "/v1") {
		t.Fatalf("gateway connection = %v", body["connection"])
	}
	if len(launcher.procs) != 0 {
		t.Fatalf("setup started %d models", len(launcher.procs))
	}

	status, body = appRequest(t, http.MethodGet, base+"/api/v1/apps/demo/status?version=1.0.0", "")
	if status != 200 || len(body["models"].([]any)) != 1 {
		t.Fatalf("status = %d %v", status, body)
	}
	model, _ := body["models"].([]any)[0].(map[string]any)
	if model["model"] != "a/one:1" || model["ref"] != nil {
		t.Fatalf("app model must expose the model id only: %v", model)
	}

	status, _ = appRequest(t, http.MethodDelete, base+"/api/v1/apps/demo?version=1.0.0", "")
	if status != 200 {
		t.Fatalf("uninstall = %d", status)
	}
	status, _ = appRequest(t, http.MethodGet, base+"/api/v1/apps/demo/status?version=1.0.0", "")
	if status != 404 {
		t.Fatalf("status after uninstall = %d", status)
	}
}
