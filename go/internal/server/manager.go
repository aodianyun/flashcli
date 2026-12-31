package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"github.com/aodianyun/flashcli/go/internal/ref"
	"github.com/aodianyun/flashcli/go/internal/serveopts"
)

// ErrResourceExhausted indicates that loading another model would exceed the
// configured slot limit or available GPU memory.
var ErrResourceExhausted = errors.New("resource exhausted")

// ServeProcess, Launcher, OptionLauncher and LoadOptions come from the shared
// internal/modelrun package.
type ServeProcess = modelrun.ServeProcess
type Launcher = modelrun.Launcher
type OptionLauncher = modelrun.OptionLauncher
type LoadOptions = modelrun.LoadOptions

// ManagerOptions controls model admission.
type ManagerOptions struct {
	// MaxLoaded is the maximum number of resident models. Zero means no slot
	// limit; admission then relies on the bundle's resources.min_vram_mib.
	MaxLoaded int
	// GPU returns the current accelerator inventory. Nil falls back to gpu.ProbeHost.
	GPU func(context.Context) ([]gpu.Device, error)
	// Inspect reads a bundle's admission metadata. Nil uses inspectBundle.
	Inspect func(string) (BundleInfo, error)
	// ServeSettings stores per-model host/port/serve options. Nil disables them.
	ServeSettings *serveSettingsStore
	// StatePath persists the model-page loaded set so a daemon restart (for
	// example after a reboot with autostart enabled) restores it. Empty
	// disables persistence.
	StatePath string
	// StartTimeout bounds one serve start (process spawn + readiness). Zero uses
	// defaultStartTimeout. The scheduler applies the same budget as a backstop.
	StartTimeout time.Duration
}

// defaultStartTimeout is the readiness budget for one model start. It covers
// interpreter/venv resolution, weight load and graph capture on real hardware;
// a bundle that needs longer must raise resident_start_timeout_seconds.
const defaultStartTimeout = 120 * time.Second

// Manager owns resident serve processes.
type Manager struct {
	mu        sync.Mutex
	instances map[string]*instance
	loading   map[string]chan struct{}
	launcher  Launcher
	opts      ManagerOptions
	pending   int
	// notify is closed and replaced whenever a resident's health snapshot
	// changes, waking waitDrained/event-driven waiters without polling.
	notify chan struct{}
	// restoring suppresses persistence while RestoreModels replays the saved
	// set, so a model that fails to load now is not dropped from the file.
	restoring bool
}

type instance struct {
	ref      string
	process  ServeProcess
	loadedAt time.Time
	// owners are the applications (and "model" for the model page) that asked
	// for this instance. The process stops only when the last owner releases it,
	// so two applications using the same bundle do not kill each other's model.
	owners       map[string]struct{}
	capabilities []string
	// health is the last admission snapshot read from the child's /health (or
	// updated from its response headers). healthAt is when it was recorded.
	health      modelrun.ServeHealth
	healthAt    time.Time
	healthKnown bool
	// routesKnown is true once a full /health read populated GatedRoutes. Routes
	// are static per process generation, so they stay valid after the counts
	// go stale; only counts are freshness-bounded.
	routesKnown bool
}

// ownerModel marks a legacy admin/model-page instance. The daemon no longer
// exposes a start route and the model page does not start processes; the
// scheduler is the only production owner. Kept for in-process tests and the
// CLI manager surface.
const ownerModel = "model"

// ownerScheduler marks a demand-driven resident owned by the scheduler. It is
// never persisted and keeps the process alive across requests until idle stop
// or eviction.
const ownerScheduler = "scheduler"

// loadMode distinguishes admin/model-page loads from scheduler placements.
type loadMode struct {
	owner        string
	env          []string
	skipCapacity bool
}

// NewManager creates a manager with the default admission policy: no slot
// limit, so placement is driven by GPU/CPU resources (max_loaded=0).
func NewManager(l Launcher) *Manager {
	return NewManagerWithOptions(l, ManagerOptions{})
}

// NewManagerWithOptions creates a manager with explicit admission policy.
func NewManagerWithOptions(l Launcher, opts ManagerOptions) *Manager {
	return &Manager{
		instances: map[string]*instance{},
		loading:   map[string]chan struct{}{},
		launcher:  l,
		opts:      opts,
		notify:    make(chan struct{}),
	}
}

func (m *Manager) notifyChangedLocked() {
	if m.notify == nil {
		m.notify = make(chan struct{})
		return
	}
	close(m.notify)
	m.notify = make(chan struct{})
}

// HealthNotify returns a channel closed on the next health snapshot change.
func (m *Manager) HealthNotify() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.notify == nil {
		m.notify = make(chan struct{})
	}
	return m.notify
}

// Load starts a serve process for ref if it is not already resident.
func (m *Manager) Load(ctx context.Context, refStr string) (*InstanceInfo, error) {
	return m.loadOwnedMode(ctx, refStr, nil, loadMode{owner: ownerModel})
}

// LoadWithProgress is Load with coarse progress events (bundle/weights/venv).
func (m *Manager) LoadWithProgress(ctx context.Context, refStr string, progress func(phase, message string)) (*InstanceInfo, error) {
	return m.loadOwnedMode(ctx, refStr, progress, loadMode{owner: ownerModel})
}

// LoadFor is the legacy in-process owner API (tests/CLI). The daemon's
// production residents are scheduler-owned via LoadScheduled; apps only prepare
// disk assets.
func (m *Manager) LoadFor(ctx context.Context, refStr, owner string) (*InstanceInfo, error) {
	return m.loadOwnedMode(ctx, refStr, nil, loadMode{owner: owner})
}

// LoadForWithProgress is LoadFor with coarse progress events.
func (m *Manager) LoadForWithProgress(ctx context.Context, refStr, owner string, progress func(phase, message string)) (*InstanceInfo, error) {
	return m.loadOwnedMode(ctx, refStr, progress, loadMode{owner: owner})
}

// LoadScheduled starts (or joins) a demand-driven resident. The scheduler has
// already admitted the placement, so the admin slot/VRAM check is skipped and
// the ref is never persisted as model-page intent.
func (m *Manager) LoadScheduled(ctx context.Context, refStr string, env []string) (*InstanceInfo, error) {
	return m.loadOwnedMode(ctx, refStr, nil, loadMode{owner: ownerScheduler, env: env, skipCapacity: true})
}

func (m *Manager) loadOwnedMode(ctx context.Context, refStr string, progress func(phase, message string), mode loadMode) (*InstanceInfo, error) {
	owner := mode.owner
	for {
		m.mu.Lock()
		if inst, ok := m.instances[refStr]; ok {
			// A child that died outside the Manager (crash, OOM kill) must not
			// be handed out as a live instance: reload instead.
			if inst.process.Running() {
				addOwnerLocked(inst, owner)
				if owner == ownerModel && !m.restoring {
					m.persistModelsLocked()
				}
				info := infoFor(inst)
				m.mu.Unlock()
				return &info, nil
			}
			delete(m.instances, refStr)
			m.mu.Unlock()
			_ = inst.process.Stop(context.Background())
			continue
		}
		if wait, ok := m.loading[refStr]; ok {
			m.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		wait := make(chan struct{})
		m.loading[refStr] = wait
		m.mu.Unlock()

		info, err := m.load(ctx, refStr, progress, mode)
		m.mu.Lock()
		delete(m.loading, refStr)
		close(wait)
		if err == nil {
			if inst, ok := m.instances[refStr]; ok {
				addOwnerLocked(inst, owner)
				if owner == ownerModel && !m.restoring {
					m.persistModelsLocked()
				}
				info = infoFor(inst)
			}
		}
		m.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return &info, nil
	}
}

func addOwnerLocked(inst *instance, owner string) {
	if owner == "" {
		return
	}
	if inst.owners == nil {
		inst.owners = map[string]struct{}{}
	}
	inst.owners[owner] = struct{}{}
}

func (m *Manager) load(ctx context.Context, refStr string, progress func(phase, message string), mode loadMode) (InstanceInfo, error) {
	if m.launcher == nil {
		return InstanceInfo{}, errors.New("serve launcher is not configured")
	}
	if progress != nil && !ref.IsFlashHub(refStr) {
		progress("prepare", "preparing local bundle")
	}
	inspect := m.opts.Inspect
	if inspect == nil {
		inspect = inspectBundle
	}
	bundle, err := inspect(refStr)
	if err != nil {
		return InstanceInfo{}, err
	}
	if bundle.RunOnly {
		name := bundle.Name
		if name == "" {
			name = refStr
		}
		return InstanceInfo{}, fmt.Errorf("bundle %q is run-only (no serve entry); use `flashcli run %s`", name, refStr)
	}
	m.mu.Lock()
	if !mode.skipCapacity {
		if err := m.checkCapacityLocked(ctx, bundle); err != nil {
			m.mu.Unlock()
			return InstanceInfo{}, err
		}
	}
	m.pending++
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.pending--
		m.mu.Unlock()
	}()
	settings := ModelServeSettings{}
	if m.opts.ServeSettings != nil {
		settings = m.opts.ServeSettings.Get(refStr)
	}
	serveHost := strings.TrimSpace(settings.Host)
	// Child serve endpoints are internal; always bind loopback even if a saved
	// option asks for a LAN address.
	switch serveHost {
	case "", "127.0.0.1", "localhost", "::1":
	default:
		serveHost = "127.0.0.1"
	}
	port := settings.Port
	if port > 0 {
		if !modelrun.PortAvailable(port) {
			return InstanceInfo{}, fmt.Errorf("serve port %d is already in use", port)
		}
	} else {
		var err error
		port, err = modelrun.FreePort()
		if err != nil {
			return InstanceInfo{}, err
		}
	}
	flags, err := serveopts.Flags(bundle.ServeOptions, settings.Options)
	if err != nil {
		return InstanceInfo{}, err
	}
	var proc ServeProcess
	if ol, ok := m.launcher.(OptionLauncher); ok {
		proc, err = ol.StartWithOptions(ctx, refStr, LoadOptions{Host: serveHost, Port: port, Flags: flags, Env: mode.env})
	} else {
		proc, err = m.launcher.Start(ctx, refStr, port)
	}
	if err != nil {
		return InstanceInfo{}, err
	}
	// Shared readiness loop with apps.Service: same 250 ms poll and last-log
	// error, so a model start behaves the same from the 模型 page and an app.
	started := time.Now()
	budget := m.opts.StartTimeout
	if budget <= 0 {
		budget = defaultStartTimeout
	}
	err = modelrun.WaitHealthy(ctx, proc, budget, func(line string) {
		if progress != nil {
			progress("progress", line)
		}
	})
	if err != nil {
		logTail := strings.TrimSpace(proc.LastLog())
		_ = proc.Stop(context.Background())
		label := modelIDForRef(refStr)
		cause := host.RedactRef(err, refStr, label)
		detail := startFailureDetail(refStr, label, err, time.Since(started), logTail)
		if bundle.MinVRAMMiB <= 0 && looksLikeOOM(err.Error()+" "+logTail) {
			return InstanceInfo{}, fmt.Errorf(
				"serve process for %s failed%s: %w (the bundle does not declare resources.min_vram_mib; set it to the measured peak VRAM so flashserver can place it safely)",
				label, detail, cause)
		}
		return InstanceInfo{}, fmt.Errorf("serve process for %s failed%s: %w", label, detail, cause)
	}
	inst := &instance{
		ref: refStr, process: proc, loadedAt: time.Now().UTC(),
		capabilities: append([]string(nil), bundle.Capabilities...),
	}
	if health, err := readServeHealth(ctx, proc); err == nil {
		inst.health = health
		inst.healthAt = time.Now()
		inst.healthKnown = true
		inst.routesKnown = true
	}
	m.mu.Lock()
	if existing, ok := m.instances[refStr]; ok {
		info := infoFor(existing)
		m.mu.Unlock()
		_ = proc.Stop(context.Background())
		return info, nil
	}
	m.instances[refStr] = inst
	info := infoFor(inst)
	m.mu.Unlock()
	return info, nil
}

// Unload stops a resident model regardless of its owners (model page action).
func (m *Manager) Unload(ctx context.Context, refStr string) error {
	_, err := m.UnloadIfLoaded(ctx, refStr)
	return err
}

// UnloadIfLoaded stops a resident model and reports whether it was resident.
func (m *Manager) UnloadIfLoaded(ctx context.Context, refStr string) (bool, error) {
	m.mu.Lock()
	inst, ok := m.instances[refStr]
	if ok {
		delete(m.instances, refStr)
		m.persistModelsLocked()
	}
	m.mu.Unlock()
	if !ok {
		return false, nil
	}
	return true, inst.process.Stop(ctx)
}

// ReleaseFor removes one application's claim on a resident model and stops the
// process only when no owner remains. It reports whether the Manager owned the
// instance (false means the caller should fall back to a recorded pid).
func (m *Manager) ReleaseFor(ctx context.Context, refStr, owner string) (bool, error) {
	m.mu.Lock()
	inst, ok := m.instances[refStr]
	if !ok {
		m.mu.Unlock()
		return false, nil
	}
	if owner != "" {
		delete(inst.owners, owner)
	}
	if len(inst.owners) > 0 {
		m.mu.Unlock()
		return true, nil
	}
	delete(m.instances, refStr)
	m.persistModelsLocked()
	m.mu.Unlock()
	return true, inst.process.Stop(ctx)
}

// InstanceInfo is the public view of a resident model.
type InstanceInfo struct {
	// Model is the external model id; Ref is the internal bundle ref.
	Model        string    `json:"model"`
	Ref          string    `json:"-"`
	State        string    `json:"state"`
	Endpoint     string    `json:"endpoint"`
	PID          int       `json:"pid"`
	LoadedAt     time.Time `json:"loaded_at"`
	Capabilities []string  `json:"capabilities"`
	// VRAMBytes is the resident process's device memory from the GPU process
	// table (0 when the probe is unavailable).
	VRAMBytes int64 `json:"vram_bytes"`
	// OutputTokensPerSecond is the recent output speed from request analytics.
	OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
	// ActiveRequests is the scheduler's live lease count for this model.
	ActiveRequests int `json:"active_requests"`
}

func infoFor(inst *instance) InstanceInfo {
	return InstanceInfo{
		Model: modelview.PublicModelID(modelview.Model{Ref: inst.ref}),
		Ref:   inst.ref, State: "ready", Endpoint: inst.process.Endpoint(),
		PID: inst.process.PID(), LoadedAt: inst.loadedAt,
		Capabilities: append([]string(nil), inst.capabilities...),
	}
}

// readServeHealth reads the admission snapshot from a serve child. Backends
// that do not publish /health (native/script) report no snapshot.
func readServeHealth(ctx context.Context, proc ServeProcess) (modelrun.ServeHealth, error) {
	reporter, ok := proc.(modelrun.HealthReporter)
	if !ok {
		return modelrun.ServeHealth{}, errors.New("serve process does not report health")
	}
	hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return reporter.Health(hctx)
}

// Claim registers an owner on an already resident model without starting one.
// It reports false when the Manager does not own that ref (for example a serve
// process started by the CLI), so the caller keeps its own endpoint and the
// Manager does not spawn a duplicate.
func (m *Manager) Claim(refStr, owner string) bool {
	if owner == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.instances[refStr]
	if !ok || !inst.process.Running() {
		return false
	}
	addOwnerLocked(inst, owner)
	return true
}

// Slots returns the current resident/pending count and configured slot limit.
func (m *Manager) Slots() (int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.instances) + m.pending, m.opts.MaxLoaded
}

// SetMaxLoaded changes the resident slot limit at runtime. Zero (or negative)
// means no limit. A smaller limit never stops a running model; it applies to
// new starts only.
func (m *Manager) SetMaxLoaded(limit int) {
	if limit < 0 {
		limit = 0
	}
	m.mu.Lock()
	m.opts.MaxLoaded = limit
	m.mu.Unlock()
}

// Busy reports whether a reference is loaded or currently being loaded.
func (m *Manager) Busy(ref string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.instances[ref]; ok {
		return true
	}
	_, ok := m.loading[ref]
	return ok
}

// IsRunning reports whether a loaded instance's process is still alive.
func (m *Manager) IsRunning(refStr string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.instances[refStr]
	if !ok {
		return false
	}
	return inst.process.Running()
}

// List returns resident models.
func (m *Manager) List() []InstanceInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]InstanceInfo, 0, len(m.instances))
	for ref, inst := range m.instances {
		// Drop children that exited without an unload, so the model page does
		// not advertise a dead instance (and the next load starts fresh).
		if !inst.process.Running() {
			delete(m.instances, ref)
			continue
		}
		out = append(out, infoFor(inst))
	}
	return out
}

// Endpoint returns the loopback endpoint of a loaded model.
func (m *Manager) Endpoint(refStr string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.instances[refStr]
	if !ok || inst.process == nil {
		return "", false
	}
	return inst.process.Endpoint(), true
}

// Health returns the cached admission snapshot when it is fresh enough to
// fast-fail without asking the child.
func (m *Manager) Health(refStr string) (modelrun.ServeHealth, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.instances[refStr]
	if !ok || !inst.healthKnown || time.Since(inst.healthAt) > 2*time.Second {
		return modelrun.ServeHealth{}, false
	}
	return inst.health, true
}

// ProbeHealth refreshes the admission snapshot from the child's /health.
func (m *Manager) ProbeHealth(ctx context.Context, refStr string) (modelrun.ServeHealth, bool) {
	m.mu.Lock()
	inst := m.instances[refStr]
	m.mu.Unlock()
	if inst == nil || inst.process == nil || !inst.process.Running() {
		return modelrun.ServeHealth{}, false
	}
	health, err := readServeHealth(ctx, inst.process)
	if err != nil {
		return modelrun.ServeHealth{}, false
	}
	m.mu.Lock()
	if cur := m.instances[refStr]; cur == inst {
		inst.health = health
		inst.healthAt = time.Now()
		inst.healthKnown = true
		inst.routesKnown = true
		m.notifyChangedLocked()
	}
	m.mu.Unlock()
	return health, true
}

// GatedRoutes returns the cached gated-route set for the current instance.
// Routes are immutable for one child process, so they are not subject to the
// health-count freshness window. ok is false until a full /health read has
// populated them (callers must treat unknown as gated).
func (m *Manager) GatedRoutes(refStr string) ([]modelrun.RouteKey, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.instances[refStr]
	if !ok || !inst.routesKnown {
		return nil, false
	}
	return inst.health.GatedRoutes, true
}

// InferenceBusy reports whether the serve host still has running or queued
// gated work. It uses a fresh cache when possible, otherwise a short probe; an
// unreachable child reports not busy so the caller can stop a dead process.
func (m *Manager) InferenceBusy(refStr string) bool {
	m.mu.Lock()
	inst := m.instances[refStr]
	fresh := inst != nil && inst.healthKnown && time.Since(inst.healthAt) < 2*time.Second
	var health modelrun.ServeHealth
	if fresh {
		health = inst.health
	}
	m.mu.Unlock()
	if !fresh {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		probed, ok := m.ProbeHealth(ctx, refStr)
		cancel()
		if !ok {
			return false
		}
		health = probed
	}
	if health.State != "" {
		return health.State != "idle"
	}
	return health.ActiveTasks > 0 || health.QueueDepth > 0 || health.InFlight > 0
}

// RecordHealthHeaders updates the cached snapshot from a proxied response.
// It keeps fast-fail data fresh without polling every resident.
func (m *Manager) RecordHealthHeaders(refStr string, header http.Header) {
	active, aerr := strconv.Atoi(header.Get("X-Flashcli-Active-Tasks"))
	queued, qerr := strconv.Atoi(header.Get("X-Flashcli-Queue-Depth"))
	if aerr != nil || qerr != nil {
		return
	}
	health := modelrun.ServeHealth{ActiveTasks: active, QueueDepth: queued}
	if max, err := strconv.Atoi(header.Get("X-Flashcli-Queue-Max")); err == nil {
		health.QueueMax = max
	}
	if inFlight, err := strconv.Atoi(header.Get("X-Flashcli-In-Flight")); err == nil {
		health.InFlight = inFlight
	}
	if state := header.Get("X-Flashcli-State"); state != "" {
		health.State = state
	}
	if idle := header.Get("X-Flashcli-Idle"); idle != "" {
		health.Idle = idle == "1"
	}
	m.mu.Lock()
	if inst := m.instances[refStr]; inst != nil {
		health.GatedRoutes = inst.health.GatedRoutes
		health.QueueMax = max(health.QueueMax, inst.health.QueueMax)
		health.InferenceBusy = health.ActiveTasks > 0
		inst.health = health
		inst.healthAt = time.Now()
		inst.healthKnown = true
		m.notifyChangedLocked()
	}
	m.mu.Unlock()
}

// Drain asks the serve host to stop accepting new requests while in-flight
// work finishes. Returns an error when the host does not expose the control
// endpoint (older bundle package) or is unreachable.
func (m *Manager) Drain(ctx context.Context, refStr string) error {
	return m.serveControl(ctx, refStr, "/__flashcli/drain")
}

// Resume clears a drain when the stop decision was abandoned.
func (m *Manager) Resume(ctx context.Context, refStr string) error {
	return m.serveControl(ctx, refStr, "/__flashcli/resume")
}

// DrainWait asks the serve host to drain and, when the host supports the
// blocking drain endpoint, waits until it becomes idle or the timeout elapses.
// supported is false for an older serve host that ignores the query; the drain
// request itself was still accepted and the caller should fall back to probing
// /health. DrainWait updates the cached health snapshot on success.
func (m *Manager) DrainWait(ctx context.Context, refStr string, timeout time.Duration) (health modelrun.ServeHealth, supported bool, err error) {
	m.mu.Lock()
	inst := m.instances[refStr]
	m.mu.Unlock()
	if inst == nil || inst.process == nil || !inst.process.Running() {
		return modelrun.ServeHealth{}, false, errors.New("serve process is not running")
	}
	if _, ok := inst.process.(modelrun.HealthReporter); !ok {
		return modelrun.ServeHealth{}, false, errors.New("serve process does not support drain control")
	}
	if timeout <= 0 {
		timeout = drainIdleWaitDefault
	}
	ms := timeout.Milliseconds()
	reqCtx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()
	endpoint := inst.process.Endpoint() + "/__flashcli/drain?wait=1&timeout_ms=" + strconv.FormatInt(ms, 10)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, nil)
	if err != nil {
		return modelrun.ServeHealth{}, false, err
	}
	resp, err := (&http.Client{Timeout: timeout + 2*time.Second}).Do(req)
	if err != nil {
		return modelrun.ServeHealth{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return modelrun.ServeHealth{}, false, fmt.Errorf("/__flashcli/drain HTTP %d", resp.StatusCode)
	}
	blob, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return modelrun.ServeHealth{}, false, err
	}
	if len(strings.TrimSpace(string(blob))) == 0 {
		return modelrun.ServeHealth{}, false, nil
	}
	var payload struct {
		Drained *bool `json:"drained"`
		modelrun.ServeHealth
	}
	if err := json.Unmarshal(blob, &payload); err != nil || payload.Drained == nil {
		// Older host replies {"status":"draining"} (or an empty body) and
		// ignores the wait parameter. Treat it as unsupported so the scheduler
		// falls back to the bounded health probe path.
		return modelrun.ServeHealth{}, false, nil
	}
	health = payload.ServeHealth
	if health.ActiveTasks == 0 && health.InferenceBusy {
		health.ActiveTasks = 1
	}
	if health.State == "" && health.ActiveTasks == 0 && health.QueueDepth == 0 && health.InFlight == 0 {
		health.State = "idle"
	}
	m.mu.Lock()
	if cur := m.instances[refStr]; cur == inst {
		inst.health = health
		inst.healthAt = time.Now()
		inst.healthKnown = true
		inst.routesKnown = true
		m.notifyChangedLocked()
	}
	m.mu.Unlock()
	return health, true, nil
}

const drainIdleWaitDefault = 5 * time.Second

func (m *Manager) serveControl(ctx context.Context, refStr, path string) error {
	m.mu.Lock()
	inst := m.instances[refStr]
	m.mu.Unlock()
	if inst == nil || inst.process == nil || !inst.process.Running() {
		return errors.New("serve process is not running")
	}
	if _, ok := inst.process.(modelrun.HealthReporter); !ok {
		return errors.New("serve process does not support drain control")
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, inst.process.Endpoint()+path, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s HTTP %d", path, resp.StatusCode)
	}
	return nil
}

// Close stops all resident models.
func (m *Manager) Close(ctx context.Context) {
	_, _ = m.CloseWithCount(ctx)
}

// CloseWithCount stops all residents and reports how many stopped cleanly and
// how many failed. Stop failures are logged by model id (the bundle ref stays
// internal); a failure means the child did not exit within the stop context.
func (m *Manager) CloseWithCount(ctx context.Context) (stopped, failed int) {
	m.mu.Lock()
	instances := m.instances
	m.instances = map[string]*instance{}
	m.mu.Unlock()
	for ref, inst := range instances {
		if err := inst.process.Stop(ctx); err != nil {
			failed++
			log.Printf("shutdown: stop %s: %v", modelIDForRef(ref), err)
			continue
		}
		stopped++
	}
	return stopped, failed
}

// modelsStateFile is the persisted model-page intent.
type modelsStateFile struct {
	Models []string `json:"models"`
}

// persistModelsLocked writes the model-page loaded set (models with the "model"
// owner); app-only models are restored from the app registry instead.
func (m *Manager) persistModelsLocked() {
	if m.opts.StatePath == "" || m.restoring {
		return
	}
	refs := make([]string, 0, len(m.instances))
	for refStr, inst := range m.instances {
		if _, ok := inst.owners[ownerModel]; ok {
			refs = append(refs, refStr)
		}
	}
	m.writeModelsStateLocked(refs)
}

func (m *Manager) writeModelsStateLocked(refs []string) {
	if m.opts.StatePath == "" {
		return
	}
	sort.Strings(refs)
	blob, err := json.MarshalIndent(modelsStateFile{Models: refs}, "", "  ")
	if err != nil {
		log.Printf("persist loaded models: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.opts.StatePath), 0o755); err != nil {
		log.Printf("persist loaded models: %v", err)
		return
	}
	tmp := m.opts.StatePath + ".tmp"
	if err := os.WriteFile(tmp, append(blob, '\n'), 0o644); err != nil {
		log.Printf("persist loaded models: %v", err)
		return
	}
	if err := os.Rename(tmp, m.opts.StatePath); err != nil {
		log.Printf("persist loaded models: %v", err)
	}
}

// RestoreModels loads the model-page set saved before the daemon stopped (for
// example after a reboot with autostart enabled). Failures are returned; the
// saved set is kept so a later start can retry.
func (m *Manager) RestoreModels(ctx context.Context) []error {
	if m.opts.StatePath == "" {
		return nil
	}
	blob, err := os.ReadFile(m.opts.StatePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return []error{err}
	}
	var file modelsStateFile
	if err := json.Unmarshal(blob, &file); err != nil {
		return []error{fmt.Errorf("parse %s: %w", m.opts.StatePath, err)}
	}
	if len(file.Models) == 0 {
		return nil
	}
	m.mu.Lock()
	m.restoring = true
	m.mu.Unlock()
	var errs []error
	for _, refStr := range file.Models {
		if _, err := m.Load(ctx, refStr); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", refStr, err))
		}
	}
	m.mu.Lock()
	m.restoring = false
	// Keep the original intent; a model that could not load now is retried on
	// the next daemon start instead of silently disappearing.
	m.writeModelsStateLocked(file.Models)
	m.mu.Unlock()
	return errs
}

func (m *Manager) checkCapacityLocked(ctx context.Context, b BundleInfo) error {
	loaded := len(m.instances) + m.pending
	maxLoaded := m.opts.MaxLoaded
	if maxLoaded > 0 && loaded >= maxLoaded {
		return fmt.Errorf("%w: model slot limit reached (%d)", ErrResourceExhausted, maxLoaded)
	}
	if b.MinVRAMMiB <= 0 {
		return nil
	}
	probe := m.opts.GPU
	if probe == nil {
		probe = gpu.ProbeHost
	}
	devices, err := probe(ctx)
	if err != nil {
		return fmt.Errorf("%w: cannot inspect GPU memory: %v", ErrResourceExhausted, err)
	}
	var total int64
	for _, d := range devices {
		if d.MemoryTotal > total {
			total = d.MemoryTotal
		}
	}
	// The explicit management load is a capability/feasibility check: it only
	// verifies that the largest GPU can ever hold the declared requirement.
	// Free-VRAM admission and placement belong to the scheduler.
	need := b.MinVRAMMiB * 1024 * 1024
	if total < need {
		return fmt.Errorf("%w: need %d MiB VRAM, largest GPU has %d MiB total", ErrResourceExhausted, b.MinVRAMMiB, total/(1024*1024))
	}
	return nil
}

// BundleInfo is the admission metadata read from a bundle manifest.
type BundleInfo struct {
	Name         string
	RunOnly      bool
	EngineServe  bool
	MinVRAMMiB   int64
	MinRAMMiB    int64
	GPUCount     int
	ServeOptions []serveopts.Spec
	Capabilities []string
	// Manifest is the raw parsed manifest, used by scheduler placement.
	Manifest *manifest.Manifest
}

func inspectBundle(refStr string) (BundleInfo, error) {
	info, _, err := loadBundleInfo(refStr)
	return info, err
}

// startFailureDetail adds the elapsed time and the child's last log line to a
// start error. Without it the daemon only said "timeout after 2m0s" and the
// actual loader state stayed in the per-model serve log.
func startFailureDetail(refStr, label string, err error, elapsed time.Duration, logTail string) string {
	detail := fmt.Sprintf(" after %s", elapsed.Round(time.Second))
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "timeout after") {
		detail += "; raise resident_start_timeout_seconds if this model legitimately needs longer"
	}
	if line := lastNonEmptyLine(logTail); line != "" {
		if len(line) > maxStartDetailLen {
			line = line[:maxStartDetailLen] + "..."
		}
		detail += "; last log: " + host.RedactRef(errors.New(line), refStr, label).Error()
	}
	return " (" + detail + ")"
}

// maxStartDetailLen bounds the serve log line quoted in a start error.
const maxStartDetailLen = 200

func lastNonEmptyLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

func looksLikeOOM(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"out of memory",
		"outofmemory",
		"cuda_error_out_of_memory",
		"cublas_status_alloc_failed",
		"hip error: out of memory",
		"hiperroroutofmemory",
		"std::bad_alloc",
		"cannot allocate memory",
		"memory allocation failed",
		"failed to allocate",
		"oom-kill",
		"killed process",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
