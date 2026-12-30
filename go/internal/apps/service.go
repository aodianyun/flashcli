package apps

import (
	"context"
	"errors"
	"fmt"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"io"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/device"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
)

// Service implements app install and activation for one host.
type Service struct {
	Home   string
	LogDir string
	Out    io.Writer
	// HostOS and HostArch are explicit host facts for platform-dependent
	// decisions. Empty values default to the real host only at this boundary;
	// tests inject explicit values to run both platform contracts on one host.
	HostOS   string
	HostArch string
	// Stdin is given to install commands for callers that allow interactive
	// scripts. The daemon leaves it nil (child gets the null device) so an
	// unattended install can never block on input.
	Stdin    io.Reader
	Registry *Registry
	Prepare  func(ctx context.Context, modelID, ref string) error
	// HostReady is the shared host cache readiness check (host.ModelReady). It
	// is used only to decide whether an already-installed app may take the
	// fast path; actual preparation always goes through Prepare/host.Pull.
	HostReady func(string) error
	Fetch     func(context.Context, flashhub.AppRef) ([]byte, error)
	// Resolve maps a manifest model ref (`model`, or the legacy `bundle` alias)
	// to a FlashHub bundle ref. It must resolve; an unknown model is an error.
	Resolve func(context.Context, string) (string, error)
	// DeviceID supplies the device id that scopes the shared model alias cache.
	// The daemon passes its persistent identity; standalone construction
	// defaults to device.HostID (which uses the store or FLASHCLI_DEVICE_ID).
	DeviceID func(context.Context) string
	// GatewayBaseURL is what setup scripts receive as {base_url}. Apps call the
	// flashserver OpenAI gateway; they never receive a model's child endpoint.
	// Empty uses http://127.0.0.1:8790/v1.
	GatewayBaseURL string
	// ConfirmSetup asks the local user before running a setup script. The daemon
	// leaves it nil because clients send already-confirmed script keys.
	ConfirmSetup func(SetupScript) bool
	Now          func() time.Time
	// PrepareTimeout bounds one model preparation stage. It no longer starts a
	// model process; the name is about the prepare transition.
	PrepareTimeout time.Duration
	// HeartbeatInterval refreshes a preparing state (default 30s). Tests use a
	// shorter value; zero means the default.
	HeartbeatInterval time.Duration
	// StaleAfter overrides the interrupted-operation threshold. Tests use a
	// short value to simulate a long download without waiting 10 minutes.
	StaleAfter time.Duration
	// Busy reports whether a cached ref is loaded/busy. Prepare uses it to
	// refuse replacing the ref for an identity that is still in use.
	Busy func(ref string) bool

	deviceOnce  sync.Once
	deviceValue string
}

// hostDeviceID resolves (once) the persistent device id that scopes the shared alias cache.
func (s *Service) hostDeviceID(ctx context.Context) string {
	s.deviceOnce.Do(func() { s.deviceValue = device.HostID(ctx) })
	return s.deviceValue
}

// New returns a service wired to the shared host implementation.
func New(home string) *Service {
	logDir := filepath.Join(home, "logs", "serve")
	svc := &Service{
		Home:           home,
		LogDir:         logDir,
		Out:            io.Discard,
		Registry:       NewRegistry(home),
		Now:            time.Now,
		PrepareTimeout: 120 * time.Second,
	}
	svc.Fetch = func(ctx context.Context, ref flashhub.AppRef) ([]byte, error) {
		return flashhub.NewClient().FetchAppManifest(ctx, ref)
	}
	svc.DeviceID = svc.hostDeviceID
	svc.Resolve = svc.resolveBundleRef
	svc.HostReady = host.ModelReady
	svc.Prepare = func(ctx context.Context, modelID, ref string) error {
		// Local-first pull: reuse a complete cache without re-listing the remote
		// weights, so a retry on an already prepared host works offline. The
		// explicit repair/resync path passes VerifyWeights itself.
		name, version, _ := splitAppModelID(modelID)
		if version == "" {
			_, _, v, err := modelref.Split(ref)
			if err == nil {
				version = v
			}
		}
		deviceID := ""
		if svc.DeviceID != nil {
			deviceID = svc.DeviceID(ctx)
		}
		deviceTag := modelref.DeviceTag(deviceID)
		var oldRefs []string
		if svc.Busy != nil {
			oldRefs = modelview.ModelRefsFor(name, version, deviceTag)
		}
		_, err := host.Pull(ctx, ref, host.PullOptions{
			ModelID:      modelID,
			ModelName:    name,
			ModelVersion: version,
			DeviceTag:    deviceTag,
			Replace:      svc.Busy != nil,
			OldRefs:      oldRefs,
			Busy:         svc.Busy,
			Progress: func(ev host.PullEvent) {
				if svc.Out != nil {
					fmt.Fprintf(svc.Out, "  %-8s %s\n", ev.Phase, ev.Message)
				}
			},
		})
		return err
	}
	return svc
}

// appLocks serializes mutations of one application. Services are created per
// request/frontend, so the lock must live at package scope; otherwise a
// restore and a manual activation can run concurrently.
var appLocks sync.Map

func lockApp(key string) func() {
	v, _ := appLocks.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// InstallOptions controls `app install`.
type InstallOptions struct {
	Yes       bool
	DryRun    bool
	Force     bool
	NoInstall bool
	NoModel   bool
	Bundles   []string
	// Confirm is asked before executing a shell install command. Nil means
	// "skip unless Yes".
	Confirm func(command string) bool
	// NonInteractive is set when stdin is not a terminal: without Yes there is
	// no way to ask, so the command is skipped.
	NonInteractive bool
	// OS/Arch override the platform used for the application check and for
	// picking the install command. The desktop client passes its own platform:
	// the application runs there even though the daemon runs in WSL.
	OS, Arch string
	// ScriptHandled records that the caller already executed the platform
	// install command on its own platform; the host only records it.
	ScriptHandled bool
	// PrepareOnly downloads/prepares the bundles without changing a running
	// app's state (the /prepare endpoint).
	PrepareOnly bool
}

// InstallResult describes what an install run did.
type InstallResult struct {
	State          AppState
	InstallRan     bool
	InstallSkipped bool
	AlreadyReady   bool
}

// installMu serializes installs in this process: preparing two applications at
// once would fight over disk.
var installMu sync.Mutex

// Install runs the application install flow.
func (s *Service) Install(ctx context.Context, rawRef string, opts InstallOptions) (InstallResult, error) {
	installMu.Lock()
	defer installMu.Unlock()
	ref, err := flashhub.ParseAppRef(rawRef)
	if err != nil {
		return InstallResult{}, err
	}
	raw, err := s.Fetch(ctx, ref)
	if err != nil {
		return InstallResult{}, err
	}
	m, err := Parse(raw)
	if err != nil {
		return InstallResult{}, err
	}
	if ref.Name != "" && !strings.EqualFold(ref.Name, m.Name) {
		return InstallResult{}, fmt.Errorf("application ref %q does not match manifest name %q", ref.String(), m.Name)
	}
	if ref.Version != "" && ref.Version != m.Version {
		return InstallResult{}, fmt.Errorf("application ref %q does not match manifest version %q", ref.String(), m.Version)
	}
	// Registry keys use the manifest's canonical spelling (FlashHub names are
	// case-insensitive), so list rows, job keys, and /status lookups agree.
	ref.Name = m.Name
	ref.Version = m.Version
	key := ref.String()
	unlock := lockApp(key)
	defer unlock()
	ctx = WithOwner(ctx, key)

	goos, goarch := s.hostOS(), s.hostArch()
	if opts.OS != "" {
		goos = opts.OS
	}
	if opts.Arch != "" {
		goarch = opts.Arch
	}
	// Preparing models is host-side and platform-independent; only installing
	// the application itself requires the manifest to support the client OS.
	if !opts.PrepareOnly && !Supported(m, goos, goarch) {
		return InstallResult{}, fmt.Errorf("application %s %s does not support %s/%s", key, m.Version, goos, goarch)
	}
	keyName, command, hasCommand := PlatformCommand(m, goos, goarch)
	// modelRefs are the app-facing ids from the manifest; bundleRefs are the
	// internal repositories they resolve to. Application configuration and the
	// desktop only ever see modelRefs.
	modelRefs := DefaultBundles(m, opts.Bundles)
	bundleRefs := modelRefs

	out := s.out()
	fmt.Fprintf(out, "Application: %s %s\n", m.DisplayName, m.Version)
	fmt.Fprintf(out, "Platform:    %s/%s (supported)\n", goos, goarch)
	if hasCommand {
		fmt.Fprintf(out, "Install:     [%s] %s\n", keyName, command)
	} else {
		fmt.Fprintln(out, "Install:     (none for this platform)")
	}
	fmt.Fprintf(out, "Models:      %s\n", strings.Join(modelRefs, ", "))
	if opts.DryRun {
		fmt.Fprintln(out, "\nDRY RUN: nothing installed.")
		return InstallResult{}, nil
	}

	existing, found, err := s.Registry.Get(key)
	if err != nil {
		return InstallResult{}, err
	}
	// Check the installed state first: re-running install on a ready app must
	// stay offline-even when the catalog is unreachable.
	if found && (existing.State == StateReady || existing.State == StatePrepared) && !opts.Force {
		cacheReady := true
		if s.HostReady != nil {
			for _, mdl := range existing.Models {
				if err := s.HostReady(mdl.Ref); err != nil {
					cacheReady = false
					break
				}
			}
		}
		if cacheReady {
			fmt.Fprintf(out, "\n%s %s is already installed (use --force to re-run).\n", key, m.Version)
			return InstallResult{State: existing, AlreadyReady: true}, nil
		}
		fmt.Fprintf(out, "\n%s %s is installed but its model cache is incomplete; re-preparing.\n", key, m.Version)
	}

	if !opts.NoModel {
		// The manifest is model-centric; both `model` and the legacy `bundle`
		// alias must resolve through the catalog. --no-model installs the app
		// without touching models, so it must not require catalog access.
		resolved, err := s.resolveBundles(ctx, modelRefs)
		if err != nil {
			return InstallResult{}, err
		}
		bundleRefs = resolved
	}

	state := existing
	state.Key = key
	state.Version = m.Version
	state.State = StatePlanned
	state.Error = ""
	if opts.NoModel && found && len(existing.Models) > 0 {
		// --no-model leaves the models untouched; keep the refs resolved by the
		// previous install instead of replacing them with the raw manifest refs.
		state.Models = existing.Models
	} else {
		state.Models = planModels(modelRefs, bundleRefs, existing.Models)
	}
	s.save(&state)

	res := InstallResult{}
	if !opts.NoInstall && hasCommand {
		switch {
		case opts.ScriptHandled:
			// The caller installed the application on its own platform (the
			// desktop client downloads/runs a Windows installer; models stay in
			// WSL). Record it and never execute anything here.
			fmt.Fprintf(out, "\nInstall command already handled by the client: %s\n", command)
			state.Install = InstallRecord{Command: command, Executed: true}
			res.InstallRan = true
		case IsURL(command):
			fmt.Fprintf(out, "\nDownload page: %s\n", command)
			fmt.Fprintln(out, "Open it in a browser to install the application (flashcli does not auto-download).")
			state.Install.Command = command
			state.Install.Skipped = true
			res.InstallSkipped = true
		default:
			// Without --yes, ask interactively. Only when there is no terminal
			// (no way to confirm) is the command skipped.
			run := opts.Yes
			if !run {
				switch {
				case opts.NonInteractive || opts.Confirm == nil:
					fmt.Fprintln(out, "Install command skipped: no interactive terminal to confirm (use --yes to run it).")
					state.Install.Command = command
					state.Install.Skipped = true
					res.InstallSkipped = true
					break
				case !opts.Confirm(command):
					fmt.Fprintln(out, "Install command declined.")
					state.Install.Command = command
					state.Install.Skipped = true
					res.InstallSkipped = true
					break
				default:
					run = true
				}
			}
			if !run {
				break
			}
			fmt.Fprintf(out, "\n$ %s\n", command)
			if err := s.runCommand(ctx, command); err != nil {
				return res, fmt.Errorf("install command failed: %w", s.recordOperationError(ctx, &state, existing, found, err))
			}
			state.Install = InstallRecord{Command: command, Executed: true}
			res.InstallRan = true
		}
		s.save(&state)
	}

	if !opts.NoModel {
		state.State = StatePreparing
		state.Error = ""
		state.UpdatedAt = s.now().UTC().Format(time.RFC3339)
		s.save(&state)
		// A large download can take much longer than the interrupted-operation
		// limit. Keep the stored timestamp fresh while preparing so Status does
		// not report "previous operation was interrupted" mid-download.
		stopHeartbeat := make(chan struct{})
		go s.heartbeat(key, stopHeartbeat)
		defer close(stopHeartbeat)
		for i := range state.Models {
			mdl := &state.Models[i]
			// Always run the same preparation/verification as `flashcli pull`.
			// App state is not proof that the cache is intact: a crash can leave
			// an empty bundle marker or a truncated file, and the model would
			// otherwise stay invisible in /api/v1/models.
			mdl.Prepared = false
			s.save(&state)
			// Progress text is user-facing (desktop job banner/log), so name the
			// external model id; the bundle ref stays internal.
			label := s.appModelLabel(ctx, *mdl)
			fmt.Fprintf(out, "\nPreparing model %s ...\n", label)
			if err := s.Prepare(ctx, mdl.Model, mdl.Ref); err != nil {
				return res, fmt.Errorf("prepare model %s: %w", label, s.recordOperationError(ctx, &state, existing, found, err))
			}
			mdl.Prepared = true
			s.save(&state)
		}
	}

	now := s.now().UTC().Format(time.RFC3339)
	if state.InstalledAt == "" {
		state.InstalledAt = now
	}
	state.UpdatedAt = now
	state.Error = ""
	if opts.PrepareOnly && found {
		// Keep the live state/connection of an installed app while its bundles
		// are refreshed in the background.
		state.State = existing.State
		state.Connection = existing.Connection
	} else {
		state.State = StatePrepared
		// No model process exists; apps reach the gateway after configuration.
		state.Connection = s.gatewayConnection(ctx, state.Models)
	}
	state.Error = ""
	s.save(&state)

	fmt.Fprintf(out, "\nInstalled %s %s (models prepared; run configuration to apply setup scripts)\n", key, m.Version)
	fmt.Fprintf(out, "Models:\n")
	for _, mdl := range state.Models {
		label := s.appModelLabel(ctx, mdl)
		if mdl.Endpoint != "" {
			fmt.Fprintf(out, "  - %s  %s\n", label, mdl.Endpoint)
		} else {
			fmt.Fprintf(out, "  - %s prepared\n", label)
		}
	}
	if state.Connection.BaseURL != "" {
		fmt.Fprintf(out, "Connection: %s (api_key=%s)\n", state.Connection.BaseURL, state.Connection.APIKey)
	}
	res.State = state
	return res, nil
}

// applySetupScripts runs setup scripts after activation. Interactive callers
// provide ConfirmSetup; the daemon passes already-confirmed keys. A failure is
// logged and stops the remaining scripts.
func (s *Service) applySetupScripts(ctx context.Context, key string, st *AppState, setup SetupOptions, m *Manifest) {
	// A restore (no explicit selection; the daemon has no terminal) replays the
	// pinned definitions from the last confirmed run. The scripts need the new
	// {base_url}/{model}/{api_key}, which only exist now that the models are
	// ready; no manifest fetch is needed, so a daemon restart works offline.
	if !setup.Provided && s.ConfirmSetup == nil && len(st.SetupPlan) > 0 {
		st.SetupError = ""
		if err := s.runSetupScripts(ctx, st.SetupPlan, st, st.SetupClientHome); err != nil {
			st.SetupError = setupFailure(ctx, err)
		}
		s.save(st)
		return
	}

	if m == nil && (setup.Provided || len(st.SetupScripts) > 0 || s.ConfirmSetup != nil) {
		fetched, err := s.manifestFor(ctx, key)
		if err != nil {
			if (setup.Provided && len(setup.Scripts) > 0) || len(st.SetupScripts) > 0 {
				fmt.Fprintf(s.out(), "setup skipped: %v\n", err)
				st.SetupError = setupFailure(ctx, err)
				s.save(st)
			}
			return
		}
		m = fetched
	}
	if m == nil {
		return
	}
	if len(m.Setup.Scripts) == 0 {
		if setup.Provided || len(st.SetupScripts) > 0 {
			st.SetupScripts = nil
			st.SetupPlan = nil
			s.save(st)
		}
		return
	}
	if !setup.Provided {
		if s.ConfirmSetup != nil {
			setup.Provided = true
			setup.Scripts = nil
			for _, script := range m.Setup.Scripts {
				if s.ConfirmSetup(script) {
					setup.Scripts = append(setup.Scripts, script.Key)
				}
			}
		} else {
			// Legacy state without pinned definitions: select the saved keys.
			setup.Provided = true
			setup.Scripts = append([]string(nil), st.SetupScripts...)
			setup.ClientHome = st.SetupClientHome
		}
	}
	// Pin the confirmed definitions in manifest order so a later restore can
	// run them without fetching the manifest again.
	confirmed := make(map[string]bool, len(setup.Scripts))
	for _, key := range setup.Scripts {
		confirmed[key] = true
	}
	selected := make([]SetupScript, 0, len(setup.Scripts))
	keys := make([]string, 0, len(setup.Scripts))
	for _, script := range m.Setup.Scripts {
		if confirmed[script.Key] {
			selected = append(selected, script)
			keys = append(keys, script.Key)
		}
	}
	st.SetupScripts = keys
	st.SetupPlan = selected
	if setup.ClientHome != "" {
		st.SetupClientHome = setup.ClientHome
	}
	st.SetupError = ""
	if len(selected) > 0 {
		if err := s.runSetupScripts(ctx, selected, st, setup.ClientHome); err != nil {
			st.SetupError = setupFailure(ctx, err)
		}
	}
	s.save(st)
}

// recordOperationError persists an install/prepare failure. An explicit
// cancellation is not a failure: keep a previously installed app in its prior
// state (the models are still usable) and otherwise record "canceled". The
// returned error is propagated so the job layer can report a canceled job.
func (s *Service) recordOperationError(ctx context.Context, st *AppState, previous AppState, found bool, err error) error {
	st.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	if ctx.Err() != nil {
		if found && (previous.State == StateReady || previous.State == StatePrepared) {
			st.State = previous.State
		} else {
			st.State = StateCanceled
		}
		st.Error = ""
		s.save(st)
		return ctx.Err()
	}
	st.State = StateFailed
	st.Error = err.Error()
	s.save(st)
	return err
}

// setupFailure keeps a real script/fetch failure but drops an interruption
// caused by a daemon shutdown; the next start/replay retries and a stale
// "context canceled" must not be shown as a configuration failure.
func setupFailure(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return ""
	}
	return err.Error()
}

func (s *Service) manifestFor(ctx context.Context, key string) (*Manifest, error) {
	ref, err := flashhub.ParseAppRef(key)
	if err != nil {
		return nil, err
	}
	raw, err := s.Fetch(ctx, ref)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Status returns the stored state with interrupted transitions normalized.
//
// Apps no longer own model processes, so readiness is not reconciled against a
// process table: the flashserver scheduler owns the resident lifecycle. Only an
// interrupted install/prepare transition is reported as failed.
func (s *Service) Status(ctx context.Context, key string) (AppState, error) {
	st, ok, err := s.Registry.Get(key)
	if err != nil {
		return AppState{}, err
	}
	if !ok {
		return AppState{}, fmt.Errorf("application %s is not installed", key)
	}
	changed := false
	now := s.now().UTC().Format(time.RFC3339)
	// A transitional state left behind by an interrupted run would keep the
	// UI's actions disabled forever. Installing/preparing must be restarted, so
	// they become failed; an interrupted configuration keeps the prepared app
	// and only asks for the setup scripts to be re-run.
	if isTransitional(st.State) && s.transitionExpired(&st) {
		if st.State == StateConfiguring {
			st.State = StatePrepared
			st.SetupError = "previous configuration was interrupted; run 应用配置 to retry"
			st.Error = ""
		} else {
			st.State = StateFailed
			if st.Error == "" {
				st.Error = "previous operation was interrupted"
			}
		}
		changed = true
	}
	if conn := s.gatewayConnection(ctx, st.Models); !reflect.DeepEqual(conn, st.Connection) {
		st.Connection = conn
		changed = true
	}
	if changed {
		st.UpdatedAt = now
		s.save(&st)
	}
	return st, nil
}

// heartbeat refreshes a transitional app state while a long prepare runs.
func (s *Service) heartbeat(key string, stop <-chan struct{}) {
	interval := s.HeartbeatInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			s.touch(key)
		}
	}
}

// touch updates UpdatedAt only for a transitional state. A completed or failed
// state must not be revived by a late heartbeat.
func (s *Service) touch(key string) {
	st, ok, err := s.Registry.Get(key)
	if err != nil || !ok || !isTransitional(st.State) {
		return
	}
	st.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	s.save(&st)
}

// isTransitional reports whether an operation is in progress.
func isTransitional(state string) bool {
	switch state {
	case StateInstalling, StatePreparing, StateConfiguring, StateStarting, StateStopping:
		return true
	}
	return false
}

// transitionExpired reports whether a transitional state is old enough to be an
// interrupted run. PrepareTimeout bounds one prepare/configure stage; allow
// several stages and some slack before declaring the operation dead.
func (s *Service) transitionExpired(st *AppState) bool {
	if st.UpdatedAt == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, st.UpdatedAt)
	if err != nil {
		return true
	}
	limit := s.StaleAfter
	if limit <= 0 {
		limit = s.prepareTimeout() * 2
		if limit < 10*time.Minute {
			limit = 10 * time.Minute
		}
	}
	return s.now().Sub(t) > limit
}

// Uninstall removes the app state; model caches stay unless purgeModels is set.
// The gateway scheduler owns any resident model process.
func (s *Service) Uninstall(ctx context.Context, key string, purgeModels bool) (AppState, error) {
	unlock := lockApp(key)
	defer unlock()
	st, ok, err := s.Registry.Get(key)
	if err != nil {
		return AppState{}, err
	}
	if !ok {
		return AppState{}, fmt.Errorf("application %s is not installed", key)
	}
	ctx = WithOwner(ctx, key)
	if purgeModels {
		for _, mdl := range st.Models {
			// Remove every cached ref for this model id, not only the recorded
			// one: a previous publish can remain cached after a catalog change.
			modelID := mdl.Model
			if strings.TrimSpace(modelID) == "" {
				modelID = modelview.PrimaryModelIDForRef(mdl.Ref)
			}
			refs := modelview.ModelRefs(modelID)
			if len(refs) == 0 {
				refs = []string{mdl.Ref}
			} else if !containsRef(refs, mdl.Ref) {
				refs = append(refs, mdl.Ref)
			}
			for _, ref := range refs {
				if _, err := host.RemoveCachedRef(ref); err != nil && !errors.Is(err, host.ErrNotCached) {
					return st, fmt.Errorf("remove model %s: %w", s.appModelLabel(ctx, mdl), err)
				}
			}
		}
	}
	if err := s.Registry.Update(func(m map[string]AppState) error {
		delete(m, key)
		return nil
	}); err != nil {
		return st, err
	}
	return st, nil
}

// Installed returns the installed application state map. Both flashserver and
// the CLI read installation state through this method.
func (s *Service) Installed() (map[string]AppState, error) {
	return s.Registry.Load()
}

// ResolveKey maps a user ref to the installed registry key (latest version when
// the ref omits one).
func (s *Service) ResolveKey(ref flashhub.AppRef) (string, error) {
	apps, err := s.Registry.Load()
	if err != nil {
		return "", err
	}
	prefix := ref.Name + ":"
	if ref.Version != "" {
		key := prefix + ref.Version
		if _, ok := apps[key]; ok {
			return key, nil
		}
		return "", fmt.Errorf("application %s is not installed", key)
	}
	var keys []string
	for k := range apps {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return "", fmt.Errorf("application %s is not installed", ref.Name)
	}
	sort.Strings(keys)
	return keys[len(keys)-1], nil
}

func containsRef(refs []string, want string) bool {
	for _, ref := range refs {
		if ref == want {
			return true
		}
	}
	return false
}

// ModelLogPath is the per-model serve log written by modelrun.
func (s *Service) ModelLogPath(ref string) string {
	return filepath.Join(s.LogDir, modelrun.LogName(ref))
}

func planModels(modelRefs, bundleRefs []string, existing []ModelState) []ModelState {
	byRef := map[string]ModelState{}
	for _, m := range existing {
		byRef[m.Ref] = m
	}
	out := make([]ModelState, 0, len(bundleRefs))
	for i, ref := range bundleRefs {
		st := byRef[ref]
		st.Ref = ref
		if i < len(modelRefs) {
			st.Model = modelRefs[i]
		}
		st.ID = ModelName(ref)
		out = append(out, st)
	}
	return out
}

func (s *Service) gatewayBaseURL() string {
	if v := strings.TrimSpace(s.GatewayBaseURL); v != "" {
		v = strings.TrimRight(v, "/")
		if strings.HasSuffix(v, "/v1") {
			return v
		}
		return v + "/v1"
	}
	return "http://127.0.0.1:8790/v1"
}

// gatewayConnection describes how an app reaches the flashserver gateway. It
// exposes model ids only: bundle refs are an internal host detail and must not
// leak into application configuration.
func (s *Service) gatewayConnection(ctx context.Context, models []ModelState) Connection {
	conn := Connection{BaseURL: s.gatewayBaseURL(), APIKey: "local"}
	for _, m := range models {
		if id := s.appModelRef(ctx, m); id != "" {
			conn.Models = append(conn.Models, id)
		}
	}
	return conn
}

// appModelRef returns the app-facing model id. Older state (written before
// ModelState.Model existed) only has the bundle ref; reverse-map it through the
// shared alias cache. When the id cannot be recovered, return empty instead of
// leaking the internal ref into application configuration.
func (s *Service) appModelRef(ctx context.Context, m ModelState) string {
	if model := strings.TrimSpace(m.Model); model != "" {
		return model
	}
	ref := strings.TrimSpace(m.Ref)
	if ref == "" {
		return ""
	}
	if id := modelview.PrimaryModelIDForRef(ref); id != "" {
		return id
	}
	deviceID := ""
	if s.DeviceID != nil {
		deviceID = s.DeviceID(ctx)
	}
	cache := modelref.OpenCache(modelref.DefaultCachePath(), deviceID)
	if requested := cache.RequestedForRef(ref); requested != "" {
		return requested
	}
	return ""
}

// appModelLabel is a non-leaking label for logs and errors: the external model
// id, otherwise the manifest model id, never the internal bundle ref.
func (s *Service) appModelLabel(ctx context.Context, m ModelState) string {
	if id := s.appModelRef(ctx, m); id != "" {
		return id
	}
	if id := strings.TrimSpace(m.ID); id != "" {
		return id
	}
	return "model"
}

// Setup marks an installed app configured and runs its confirmed setup scripts.
// It never starts a model process: inference is served by the gateway.
func (s *Service) Setup(ctx context.Context, key string) (AppState, error) {
	return s.SetupWithSetup(ctx, key, SetupOptions{})
}

// SetupWithSetup is Setup with an explicit setup-script selection.
func (s *Service) SetupWithSetup(ctx context.Context, key string, setup SetupOptions) (AppState, error) {
	unlock := lockApp(key)
	defer unlock()
	var st AppState
	var ok bool
	var err error
	capture := s.beginCapture()
	defer func() {
		s.endCapture(capture)
		if ok {
			st.LastLog = tailLog(capture.buf.String(), 100)
			s.save(&st)
		}
	}()
	st, ok, err = s.Registry.Get(key)
	if err != nil {
		return AppState{}, err
	}
	if !ok {
		return AppState{}, fmt.Errorf("application %s is not installed", key)
	}
	for _, mdl := range st.Models {
		if strings.TrimSpace(s.appModelRef(ctx, mdl)) == "" {
			return AppState{}, fmt.Errorf("application %s has a model without an external model id; reinstall it to refresh the application state", key)
		}
	}
	ctx = WithOwner(ctx, key)
	st.State = StateConfiguring
	st.Error = ""
	st.SetupError = ""
	st.Connection = s.gatewayConnection(ctx, st.Models)
	st.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	s.save(&st)
	// Setup scripts can be slow; keep the configuring timestamp fresh so Status
	// does not report an interrupted operation mid-run.
	stopHeartbeat := make(chan struct{})
	go s.heartbeat(key, stopHeartbeat)
	defer close(stopHeartbeat)
	m, _ := s.manifestFor(ctx, key)
	s.applySetupScripts(ctx, key, &st, setup, m)
	st.State = StateReady
	st.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	st.LastLog = tailLog(capture.buf.String(), 100)
	s.save(&st)
	return st, nil
}

func (s *Service) runCommand(ctx context.Context, command string) error {
	name, args := ShellInvocation(runtime.GOOS, command)
	cmd := execCommand(ctx, name, args...)
	cmd.Stdout = s.out()
	cmd.Stderr = s.out()
	cmd.Stdin = s.Stdin
	return cmd.Run()
}

func (s *Service) save(st *AppState) {
	_ = s.Registry.Update(func(m map[string]AppState) error {
		m[st.Key] = *st
		return nil
	})
}

func (s *Service) out() io.Writer {
	if s.Out == nil {
		return io.Discard
	}
	return s.Out
}

// logCapture tees the operation output so it can be kept on the app state.
type logCapture struct {
	prev io.Writer
	buf  strings.Builder
}

func (c *logCapture) Write(p []byte) (int, error) {
	c.buf.Write(p)
	if c.prev != nil {
		_, _ = c.prev.Write(p)
	}
	return len(p), nil
}

func (s *Service) beginCapture() *logCapture {
	capture := &logCapture{prev: s.Out}
	s.Out = capture
	return capture
}

func (s *Service) endCapture(capture *logCapture) {
	s.Out = capture.prev
}

// tailLog keeps the last max lines (the state is persisted, so keep it small).
func tailLog(text string, max int) []string {
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > max {
		lines = lines[len(lines)-max:]
	}
	return lines
}

func (s *Service) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

func (s *Service) prepareTimeout() time.Duration {
	if s.PrepareTimeout <= 0 {
		return 120 * time.Second
	}
	return s.PrepareTimeout
}

func (s *Service) hostOS() string {
	if strings.TrimSpace(s.HostOS) != "" {
		return s.HostOS
	}
	return runtime.GOOS
}

func (s *Service) hostArch() string {
	if strings.TrimSpace(s.HostArch) != "" {
		return s.HostArch
	}
	return runtime.GOARCH
}

func execCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
