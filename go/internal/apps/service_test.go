package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

func manifestJSON(bundles ...string) []byte {
	return manifestJSONFor("linux", "echo install-ok", bundles...)
}

// manifestJSONFor builds a manifest for an explicit platform, used to test the
// desktop client's platform (Windows) on a Linux test host.
func manifestJSONFor(goos, command string, bundles ...string) []byte {
	items := make([]string, 0, len(bundles))
	for _, b := range bundles {
		items = append(items, fmt.Sprintf(`{"model":%q,"default":true,"serve":{"options":{}}}`, b))
	}
	return []byte(fmt.Sprintf(`{
  "format": "flashcli-application",
  "app_format_version": 1,
  "protocol_version": 1,
  "name": "demo",
  "version": "1.0.0",
  "display_name": "Demo",
  "supported": {"os": [%q], "arch": ["x86_64", "arm64"]},
  "install": {"commands": {%q: %q}},
  "model": {"bundles": [%s]},
  "config": []
}`, goos, goos, command, strings.Join(items, ",")))
}

// fakeProc/fakeLauncher keep the old test helpers for assertions that an
// install/setup never starts a model. The service no longer owns processes.
type fakeProc struct{}

type fakeLauncher struct {
	procs   []*fakeProc
	onStart func(string)
}

func newTestService(t *testing.T, raw []byte, _ *fakeLauncher) (*Service, *[]string) {
	t.Helper()
	home := t.TempDir()
	prepared := &[]string{}
	svc := &Service{
		Home:           home,
		Out:            io.Discard,
		HostOS:         "linux",
		HostArch:       "amd64",
		Registry:       NewRegistry(home),
		Now:            func() time.Time { return time.Unix(0, 0) },
		PrepareTimeout: 2 * time.Second,
		Fetch: func(context.Context, flashhub.AppRef) ([]byte, error) {
			return raw, nil
		},
		Prepare: func(_ context.Context, _, ref string) error {
			*prepared = append(*prepared, ref)
			return nil
		},
	}
	return svc, prepared
}

func TestInstallHappyPath(t *testing.T) {
	launcher := &fakeLauncher{}
	svc, prepared := newTestService(t, manifestJSON("a/one:1", "a/two:1"), launcher)
	res, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.InstallRan {
		t.Fatal("install command did not run")
	}
	if res.State.State != StatePrepared || len(res.State.Models) != 2 {
		t.Fatalf("state = %+v", res.State)
	}
	if len(*prepared) != 2 || len(launcher.procs) != 0 {
		t.Fatalf("prepared=%v procs=%d", *prepared, len(launcher.procs))
	}
	for _, m := range res.State.Models {
		if m.PID != 0 || m.Endpoint != "" || !m.Prepared {
			t.Fatalf("model not recorded as prepared-only: %+v", m)
		}
	}
	if res.State.Connection.BaseURL != "http://127.0.0.1:8790/v1" {
		t.Fatalf("install did not advertise the gateway: %+v", res.State.Connection)
	}
	if _, err := os.Stat(svc.Registry.Path); err != nil {
		t.Fatalf("registry not written: %v", err)
	}
}

func TestInstallUsesManifestCanonicalName(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	if _, err := svc.Install(context.Background(), "DEMO", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := svc.Registry.Get("demo:1.0.0"); err != nil || !ok {
		t.Fatalf("canonical registry key missing: ok=%v err=%v", ok, err)
	}
}

func TestInstallResolvesModelRefs(t *testing.T) {
	svc, prepared := newTestService(t, manifestJSON("google/gemma-4-E2B-it:1.0.1"), &fakeLauncher{})
	var out strings.Builder
	svc.Out = &out
	svc.Resolve = func(context.Context, string) (string, error) {
		return "xym/gemma4_e2b_it:1.0.1", nil
	}
	res, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(*prepared) != 1 || (*prepared)[0] != "xym/gemma4_e2b_it:1.0.1" {
		t.Fatalf("prepared = %v", *prepared)
	}
	if len(res.State.Models) != 1 ||
		res.State.Models[0].Ref != "xym/gemma4_e2b_it:1.0.1" ||
		res.State.Models[0].Model != "google/gemma-4-E2B-it:1.0.1" ||
		res.State.Models[0].ID != "gemma4_e2b_it" {
		t.Fatalf("state models = %+v", res.State.Models)
	}
	if len(res.State.Connection.Models) != 1 ||
		res.State.Connection.Models[0] != "google/gemma-4-E2B-it:1.0.1" {
		t.Fatalf("connection models = %+v", res.State.Connection.Models)
	}
	// Install output becomes daemon job progress (shown by the desktop), so it
	// names the model id and never the internal bundle ref.
	if log := out.String(); !strings.Contains(log, "google/gemma-4-E2B-it:1.0.1") {
		t.Fatalf("install output does not name the model id: %q", log)
	} else if strings.Contains(log, "xym/gemma4_e2b_it:1.0.1") {
		t.Fatalf("install output exposes the internal bundle ref: %q", log)
	}
}

// Force reinstall must re-run Prepare even when the app state says the model is
// already prepared. Otherwise a corrupt bundle marker (for example from a
// crash) is never repaired and the model stays missing from /api/v1/models.
func TestForceReinstallRepreparesModels(t *testing.T) {
	svc, prepared := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	if len(*prepared) != 1 {
		t.Fatalf("first install prepared = %v", *prepared)
	}
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true, Force: true}); err != nil {
		t.Fatal(err)
	}
	if len(*prepared) != 2 {
		t.Fatalf("force reinstall did not re-prepare: %v", *prepared)
	}
}

// Preparing models is host-side: a Windows-only application must still be
// prepareable in WSL (the desktop doesn't offer app start/stop).
func TestPrepareOnlySkipsClientPlatformCheck(t *testing.T) {
	svc, prepared := newTestService(t, manifestJSONFor("windows", "echo install", "google/gemma:1.0.1"), &fakeLauncher{})
	svc.Resolve = func(context.Context, string) (string, error) {
		return "xym/gemma4_e2b_it:1.0.1", nil
	}
	res, err := svc.Install(context.Background(), "demo", InstallOptions{
		NoInstall: true, PrepareOnly: true, Force: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(*prepared) != 1 || (*prepared)[0] != "xym/gemma4_e2b_it:1.0.1" {
		t.Fatalf("prepared = %v", *prepared)
	}
	if res.State.State != StatePrepared {
		t.Fatalf("state = %s", res.State.State)
	}
}

func TestModelAndBundleAliasUseTheSameResolver(t *testing.T) {
	// Both spellings are model refs; the same strict resolver is used.
	legacyRaw := strings.Replace(string(manifestJSON("a/b:1")), `{"model":`, `{"bundle":`, 1)
	for name, raw := range map[string][]byte{"model": manifestJSON("a/b:1"), "bundle": []byte(legacyRaw)} {
		t.Run(name, func(t *testing.T) {
			svc, prepared := newTestService(t, raw, &fakeLauncher{})
			svc.Resolve = func(context.Context, string) (string, error) {
				return "xym/resolved:1", nil
			}
			if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
				t.Fatal(err)
			}
			if len(*prepared) != 1 || (*prepared)[0] != "xym/resolved:1" {
				t.Fatalf("prepared = %v", *prepared)
			}
		})
	}
}

func TestUnknownModelFailsForBothFields(t *testing.T) {
	legacyRaw := strings.Replace(string(manifestJSON("a/b:1")), `{"model":`, `{"bundle":`, 1)
	for name, raw := range map[string][]byte{"model": manifestJSON("a/b:1"), "bundle": []byte(legacyRaw)} {
		t.Run(name, func(t *testing.T) {
			svc, _ := newTestService(t, raw, &fakeLauncher{})
			svc.Resolve = func(context.Context, string) (string, error) {
				return "", errors.New("no catalog")
			}
			if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err == nil {
				t.Fatal("unknown model must fail")
			}
		})
	}
}

func TestInstallSkipsScriptWithoutConfirmation(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	res, err := svc.Install(context.Background(), "demo", InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.InstallRan || !res.InstallSkipped || !res.State.Install.Skipped {
		t.Fatalf("install = %+v skipped=%v", res, res.State.Install.Skipped)
	}
	if res.State.State != StatePrepared {
		t.Fatalf("state = %s", res.State.State)
	}
}

func TestInstallScriptFailureAborts(t *testing.T) {
	raw := []byte(strings.Replace(string(manifestJSON("a/one:1")), "echo install-ok", "exit 3", 1))
	launcher := &fakeLauncher{}
	svc, prepared := newTestService(t, raw, launcher)
	_, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true})
	if err == nil {
		t.Fatal("expected failure")
	}
	if len(*prepared) != 0 || len(launcher.procs) != 0 {
		t.Fatalf("prepared=%v procs=%d", *prepared, len(launcher.procs))
	}
	st, ok, _ := svc.Registry.Get("demo:1.0.0")
	if !ok || st.State != StateFailed {
		t.Fatalf("state = %+v ok=%v", st, ok)
	}
}

func TestReinstallIsIdempotent(t *testing.T) {
	launcher := &fakeLauncher{}
	svc, prepared := newTestService(t, manifestJSON("a/one:1"), launcher)
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.AlreadyReady {
		t.Fatal("second install was not reported as ready")
	}
	if len(*prepared) != 1 || len(launcher.procs) != 0 {
		t.Fatalf("prepared=%v procs=%d", *prepared, len(launcher.procs))
	}
}

// The AlreadyReady shortcut must not hide an incomplete model cache. If the
// shared host check fails, fall through to a real prepare/repair.
func TestReinstallRepairsIncompleteCache(t *testing.T) {
	svc, prepared := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	svc.HostReady = func(string) error { return errors.New("cache incomplete") }
	res, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.AlreadyReady {
		t.Fatal("incomplete cache was reported as already ready")
	}
	if len(*prepared) != 2 {
		t.Fatalf("reinstall did not re-prepare: %v", *prepared)
	}
	st, ok, _ := svc.Registry.Get("demo:1.0.0")
	if !ok || st.State != StatePrepared {
		t.Fatalf("state = %+v ok=%v", st, ok)
	}
}

func TestReinstallReadyDoesNotRequireCatalog(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	svc.Resolve = func(context.Context, string) (string, error) {
		return "", errors.New("catalog offline")
	}
	res, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true})
	if err != nil {
		t.Fatalf("reinstall of a ready app must work offline: %v", err)
	}
	if !res.AlreadyReady {
		t.Fatal("reinstall was not reported as ready")
	}
}

func TestNoModelForcePreservesResolvedRefs(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	svc.Resolve = func(context.Context, string) (string, error) {
		return "xym/resolved:1", nil
	}
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true, Force: true, NoModel: true}); err != nil {
		t.Fatal(err)
	}
	st, ok, err := svc.Registry.Get("demo:1.0.0")
	if err != nil || !ok {
		t.Fatalf("state = %+v ok=%v err=%v", st, ok, err)
	}
	if len(st.Models) != 1 || st.Models[0].Ref != "xym/resolved:1" {
		t.Fatalf("--no-model replaced the resolved refs: %+v", st.Models)
	}
}

func TestTouchRefreshesOnlyTransitionalState(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	key := "demo:1.0.0"
	old := "2000-01-01T00:00:00Z"
	svc.save(&AppState{Key: key, State: StatePreparing, UpdatedAt: old})
	svc.touch(key)
	st, ok, err := svc.Registry.Get(key)
	if err != nil || !ok {
		t.Fatalf("state = %+v ok=%v err=%v", st, ok, err)
	}
	if st.UpdatedAt == old {
		t.Fatal("a preparing state was not refreshed")
	}

	svc.save(&AppState{Key: key, State: StateFailed, UpdatedAt: old})
	svc.touch(key)
	st, _, _ = svc.Registry.Get(key)
	if st.State != StateFailed || st.UpdatedAt != old {
		t.Fatalf("a failed state was revived: %+v", st)
	}
}

func TestLongPrepareKeepsStateAlive(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	svc.Now = time.Now
	svc.HeartbeatInterval = 100 * time.Millisecond
	// AppState timestamps are RFC3339 (second precision), so the stale window
	// must be comfortably larger than one second.
	svc.StaleAfter = 2 * time.Second
	started := make(chan struct{})
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	svc.Prepare = func(context.Context, string, string) error {
		close(started)
		<-release
		return nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true})
		done <- err
	}()
	<-started
	time.Sleep(2500 * time.Millisecond)
	st, err := svc.Status(context.Background(), "demo:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StatePreparing {
		t.Fatalf("long prepare state = %s updated=%s (heartbeat did not keep it alive)", st.State, st.UpdatedAt)
	}
	released = true
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	st, _, _ = svc.Registry.Get("demo:1.0.0")
	if st.State != StatePrepared {
		t.Fatalf("final state = %s", st.State)
	}
}

func TestCancelInstallStopsPrepare(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	started := make(chan struct{})
	svc.Prepare = func(ctx context.Context, _, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := svc.Install(ctx, "demo", InstallOptions{Yes: true})
		done <- err
	}()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled install error = %v, want context.Canceled", err)
	}
	st, ok, err := svc.Registry.Get("demo:1.0.0")
	if err != nil || !ok {
		t.Fatalf("state = %+v ok=%v err=%v", st, ok, err)
	}
	if st.State != StateCanceled {
		t.Fatalf("state after cancel = %s, want %s", st.State, StateCanceled)
	}
	if st.Error != "" {
		t.Fatalf("cancel kept an error: %q", st.Error)
	}
}

// A canceled refresh must not downgrade an app that was already installed: the
// models that were usable before the operation stay usable.
func TestCancelInstallKeepsPreviousPreparedState(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	// Force re-runs the install command but keeps already-prepared models. Mark
	// the model unprepared so this test actually reaches Prepare.
	if err := svc.Registry.Update(func(m map[string]AppState) error {
		st := m["demo:1.0.0"]
		for i := range st.Models {
			st.Models[i].Prepared = false
		}
		m["demo:1.0.0"] = st
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	svc.Prepare = func(ctx context.Context, _, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := svc.Install(ctx, "demo", InstallOptions{Yes: true, Force: true})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("install did not reach Prepare")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	st, ok, err := svc.Registry.Get("demo:1.0.0")
	if err != nil || !ok {
		t.Fatalf("state = %+v ok=%v err=%v", st, ok, err)
	}
	if st.State != StatePrepared {
		t.Fatalf("state after canceled refresh = %s, want %s", st.State, StatePrepared)
	}
}

// A crash during setup scripts must not look like a broken install: the app is
// still installed/prepared, so keep it usable and ask for configuration retry.
func TestInterruptedConfigurationRevertsToPrepared(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	svc.Now = func() time.Time { return time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) }
	key := "demo:1.0.0"
	svc.save(&AppState{Key: key, State: StateConfiguring, UpdatedAt: "2000-01-01T00:00:00Z"})
	st, err := svc.Status(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StatePrepared {
		t.Fatalf("state = %s, want %s", st.State, StatePrepared)
	}
	if st.Error != "" {
		t.Fatalf("error = %q", st.Error)
	}
	if !strings.Contains(st.SetupError, "configuration was interrupted") {
		t.Fatalf("setup_error = %q", st.SetupError)
	}
}

func TestSetupUninstall(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Setup(context.Background(), "demo:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateReady {
		t.Fatalf("setup state = %+v", st)
	}
	if st.Connection.BaseURL != "http://127.0.0.1:8790/v1" {
		t.Fatalf("gateway connection = %+v", st.Connection)
	}
	if st.Models[0].PID != 0 || st.Models[0].Endpoint != "" {
		t.Fatalf("setup recorded a process: %+v", st.Models[0])
	}

	if _, err := svc.Uninstall(context.Background(), "demo:1.0.0", false); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := svc.Registry.Get("demo:1.0.0"); ok {
		t.Fatal("app still registered")
	}
}

func TestStatusKeepsFreshTransitionalState(t *testing.T) {
	svc, _ := newTestService(t, manifestJSON("a/one:1"), &fakeLauncher{})
	if _, err := svc.Install(context.Background(), "demo", InstallOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	st, ok, err := svc.Registry.Get("demo:1.0.0")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	st.State = StateStarting
	st.UpdatedAt = svc.now().UTC().Format(time.RFC3339)
	svc.save(&st)
	got, err := svc.Status(context.Background(), "demo:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateStarting {
		t.Fatalf("state = %q, want %q", got.State, StateStarting)
	}
}

func TestAppStatePublicDropsLegacyConnectionRef(t *testing.T) {
	st := AppState{
		Models: []ModelState{{ID: "legacy", Ref: "xym/legacy:1.0.0"}},
		Connection: Connection{
			BaseURL: "http://127.0.0.1:8790/v1",
			Models:  []string{"xym/legacy:1.0.0"},
		},
	}
	pub := st.Public()
	if len(pub.Connection.Models) != 0 {
		t.Fatalf("public connection leaked a ref: %+v", pub.Connection.Models)
	}
	if pub.Models[0].Ref != "" {
		t.Fatalf("public model leaked a ref: %+v", pub.Models[0])
	}
}

func TestAppModelRefNeverFallsBackToTheRef(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	svc := &Service{}
	if got := svc.appModelRef(context.Background(), ModelState{Ref: "xym/legacy:1.0.0"}); got != "" {
		t.Fatalf("appModelRef = %q, want empty instead of the internal ref", got)
	}
	if got := svc.appModelLabel(context.Background(), ModelState{ID: "legacy", Ref: "xym/legacy:1.0.0"}); got != "legacy" {
		t.Fatalf("appModelLabel = %q", got)
	}
}

func TestAppModelRefUsesTheRecordedMarkerID(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	dir := filepath.Join(paths.Bundles(), "x__legacy", "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{
		"ref": "xym/legacy:1.0.0", "model_id": "Vendor/Legacy:1.0.0",
		"cache_key": "x__legacy/1.0.0", "bundle_root": dir,
	})
	if err := os.WriteFile(filepath.Join(dir, flashhub.MarkerName), marker, 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &Service{}
	if got := svc.appModelRef(context.Background(), ModelState{Ref: "xym/legacy:1.0.0"}); got != "Vendor/Legacy:1.0.0" {
		t.Fatalf("appModelRef = %q, want the recorded model id", got)
	}
}
