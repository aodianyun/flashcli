// Package server implements the local flashserver HTTP daemon.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aodianyun/flashcli/go/internal/modelview"

	"github.com/aodianyun/flashcli/go/internal/apps"
	"github.com/aodianyun/flashcli/go/internal/cpustat"
	"github.com/aodianyun/flashcli/go/internal/errs"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/version"
)

// Source supplies local cached state to the API.
type Source interface {
	Models(context.Context) ([]modelview.Model, error)
	Storage(context.Context) ([]host.Area, error)
}

type defaultSource struct {
	DeviceID func(context.Context) string
}

func (d defaultSource) Models(ctx context.Context) ([]modelview.Model, error) {
	tag := ""
	if d.DeviceID != nil {
		tag = modelref.DeviceTag(d.DeviceID(ctx))
	}
	return modelview.ListModelsForDevice(tag)
}
func (d defaultSource) Storage(ctx context.Context) ([]host.Area, error) {
	tag := ""
	if d.DeviceID != nil {
		tag = modelref.DeviceTag(d.DeviceID(ctx))
	}
	return host.StorageForDevice(tag), nil
}

// Server is the local flashserver daemon. It schedules models; inference runs
// in separate `flashcli serve` processes.
type Server struct {
	Addr  string
	Token string
	// ManagementAuth requires a login session token (POST /api/v1/auth/login)
	// on every /api/v1/* route except login. It is off by default and enabled
	// by --management-auth / management_auth; a missing or invalid token then
	// returns 403. The /v1/* AI gateway is not affected.
	ManagementAuth bool
	// AuthPath overrides the account database (default
	// $FLASHCLI_HOME/flashserver/auth.db).
	AuthPath  string
	authState authState
	// LicenseCode is the optional FlashHub license code sent with the device
	// report. It binds this device to the license's runtime group. Empty falls
	// back to FLASHCLI_LICENSE_CODE. The full value is only exposed by the
	// loopback-only device diagnostics payload; settings return a masked tail.
	LicenseCode string
	licenseMu   sync.RWMutex
	// Runtime settings override (PATCH /api/v1/settings). Set distinguishes
	// no override from an explicit empty value that clears the report code.
	licenseOverrideSet  bool
	licenseOverrideCode string
	// HostOS and HostArch are explicit host facts used when resolving runtime
	// cells. Empty values use the real host; tests inject explicit values so
	// placement contracts run identically on every host.
	HostOS        string
	HostArch      string
	Source        Source
	Puller        Puller
	Catalog       CatalogSource
	Jobs          *JobManager
	Manager       *Manager
	GPU           func(context.Context) ([]gpu.Device, error)
	LogDir        string
	Started       time.Time
	ServeHost     string
	PublicHost    string
	ServeSettings *serveSettingsStore
	// AppService returns the shared application service (nil = default).
	AppService func() *apps.Service

	// VRAMHeadroomMiB is reserved on top of a bundle's min_vram_mib when
	// choosing a device. Zero uses the 512 MiB default.
	VRAMHeadroomMiB int

	// Demand-driven scheduler tuning and gateway behavior.
	IdleStopSeconds          int
	idleStopOverride         bool
	ResidentStartWaitSeconds int
	// ResidentStartTimeoutSeconds bounds one model start (spawn + readiness).
	// Zero uses the 120 s default; the manager and the scheduler share it.
	ResidentStartTimeoutSeconds int
	QueueTimeoutSeconds         int
	QueueMax                    int
	InferenceQueueMax           int
	InferenceWaitSeconds        int
	NonGatedTimeoutSeconds      int
	MinResidencySeconds         int
	StarvationSeconds           int
	SwitchCooldownSeconds       int
	AutoPull                    bool
	CPUFallback                 string
	// MaxUploadBytes bounds multipart inference uploads. Zero uses 256 MiB.
	MaxUploadBytes int64

	// Scheduler owns demand-driven resident lifecycle and leases.
	Scheduler *Scheduler
	// Inspect optionally overrides bundle admission metadata (tests).
	Inspect func(string) (BundleInfo, error)

	// Cached bundle admission metadata. Static GPU identity comes from the
	// shared gpu probe (via preflight.DetectGPU) and is not cached here.
	inspectMu      sync.Mutex
	inspectCache   map[string]bundleInfoCacheEntry
	gpuStaticProbe func() *preflight.GpuInfo

	// Preload persists explicit disk-preload intent across restarts.
	Preload *preloadStore

	// Policies persists per-version warm/resident scheduling policy.
	policyMu sync.Mutex
	Policies *modelPolicyStore

	// Diagnostics is the in-memory structured event ring for /api/v1/diagnostics.
	diagMu    sync.Mutex
	diagStore *diagnosticStore

	// DeviceID optionally overrides the persistent internal FlashHub device id.
	// It is never exposed by the public API.
	DeviceID string
	// DeviceStorePath overrides the platform default persistent identity store
	// path (tests and isolated deployments). Empty uses device.DefaultStorePath.
	DeviceStorePath string
	deviceOnce      sync.Once
	deviceID        string
	deviceIDErr     error
	deviceIDSource  string
	deviceIDOrigin  string
	deviceKind      string
	deviceGPUModel  string
	deviceCPUModel  string
	deviceReportMu  sync.Mutex

	modelCacheMu       sync.Mutex
	modelCache         *modelref.Cache
	modelCacheDeviceID string

	preloadMu sync.Mutex

	histMu   sync.Mutex
	history  []GpuSample
	histOnce sync.Once

	// gpuWarnOnce reports an accelerator probe failure once instead of on every
	// placement decision (inventory runs on the scheduler hot path).
	gpuWarnOnce sync.Once

	cpuMu      sync.Mutex
	cpuPrev    []cpustat.Counter
	cpuUsage   float64
	cpuPerCore []float64

	wsMu      sync.Mutex
	wsClients map[*wsClient]struct{}
	wsSnap    wsSnapshotCache

	// Request/token analytics (single-machine SQLite store).
	AnalyticsPath     string
	analyticsMu       sync.Mutex
	analyticsDB       *analyticsStore
	analyticsDisabled bool
	analyticsErrOnce  sync.Once

	// GPUProcesses optionally overrides the GPU process probe (tests).
	GPUProcesses func(context.Context) ([]gpu.Process, error)
	procMu       sync.Mutex
	procAt       time.Time
	procCache    []gpu.Process
}

// New creates a server with the default local configuration.
func New(addr string) *Server {
	if addr == "" {
		addr = "127.0.0.1:8790"
	}
	gpuProbe := gpu.ProbeHost
	store := newServeSettingsStore("")
	logDir := filepath.Join(paths.Home(), "logs", "serve")
	s := &Server{
		Addr:            addr,
		Source:          defaultSource{},
		Puller:          hostPuller{},
		Catalog:         flashhub.NewClient(),
		Jobs:            NewJobManager(),
		Manager:         NewManagerWithOptions(modelrun.ModelserveLauncher{LogDir: logDir}, ManagerOptions{GPU: gpuProbe, ServeSettings: store}),
		GPU:             gpuProbe,
		Started:         time.Now(),
		LogDir:          logDir,
		ServeSettings:   store,
		Preload:         newPreloadStore(filepath.Join(paths.Home(), "flashserver", "preload.json")),
		VRAMHeadroomMiB: 0,

		IdleStopSeconds:          600,
		ResidentStartWaitSeconds: 10,
		QueueTimeoutSeconds:      120,
		QueueMax:                 64,
		InferenceQueueMax:        16,
		InferenceWaitSeconds:     30,
		NonGatedTimeoutSeconds:   30,
		MinResidencySeconds:      60,
		StarvationSeconds:        60,
		SwitchCooldownSeconds:    60,
		AutoPull:                 true,
		CPUFallback:              "no-gpu-runtime",
	}
	s.ResidentStartTimeoutSeconds = int(defaultStartTimeout / time.Second)
	if s.Manager != nil {
		s.Manager.opts.Inspect = s.inspectBundleCached
	}
	s.buildScheduler()
	s.Source = defaultSource{DeviceID: s.deviceQueryID}
	return s
}

// logSchedulerConfig prints the effective scheduling policy once at startup.
// Diagnostics read these lines instead of guessing from the config file, which
// may have been overridden by settings.json.
func (s *Server) logSchedulerConfig() {
	maxLoaded := 0
	if s.Scheduler != nil {
		maxLoaded = s.Scheduler.opts.MaxLoaded
	}
	serverLogf("sched config max_loaded=%d (0 = no resident slot limit)", maxLoaded)
	serverLogf("sched config vram_headroom_mib=%d (placement reserve)", s.vramHeadroomMiB())
	serverLogf("sched config idle_stop_seconds=%d (stop an idle resident)", s.effectiveIdleStopSeconds())
	serverLogf("sched config placement_wait_seconds=%d (max placement wait)", s.QueueTimeoutSeconds)
	serverLogf("sched config inference_wait_seconds=%d (serve-host slot wait)", s.InferenceWaitSeconds)
	serverLogf("sched config queue_max=%d (placement waiter bound)", s.QueueMax)
	serverLogf("sched config inference_queue_max=%d (serve-host FIFO bound)", s.InferenceQueueMax)
	serverLogf("sched config non_gated_timeout_seconds=%d (non-gated request cap)", s.NonGatedTimeoutSeconds)
	serverLogf("sched config min_residency_seconds=%d (busy preemption service floor)", s.MinResidencySeconds)
	serverLogf("sched config starvation_seconds=%d (wait before busy preemption)", s.StarvationSeconds)
	serverLogf("sched config switch_cooldown_seconds=%d (min interval between preemptions)", s.SwitchCooldownSeconds)
	serverLogf("sched config resident_start_wait_seconds=%d (caller wait for health)", s.ResidentStartWaitSeconds)
	serverLogf("sched config resident_start_timeout_seconds=%d (start budget)", s.ResidentStartTimeoutSeconds)
	serverLogf("sched config auto_pull=%t cpu_fallback=%s", s.AutoPull, s.CPUFallback)
}

// buildScheduler (re)builds the resident scheduler from the current Manager and
// configuration. NewFromConfig calls it after replacing the Manager.
func (s *Server) buildScheduler() {
	// A settings-page override wins over the daemon config (including 0 =
	// disabled / unlimited). It lives outside the installed config so it is
	// writable without root; both New and NewFromConfig go through here.
	if override, ok := loadSettingsOverride(); ok {
		if override.IdleStopSeconds != nil {
			s.IdleStopSeconds = *override.IdleStopSeconds
			s.idleStopOverride = true
		}
		if override.MaxLoaded != nil && s.Manager != nil {
			s.Manager.SetMaxLoaded(*override.MaxLoaded)
		}
		if override.LicenseCode != nil {
			s.setRuntimeLicenseCode(*override.LicenseCode)
		}
	}
	maxLoaded := 0
	if s.Manager != nil {
		_, maxLoaded = s.Manager.Slots()
	}
	s.Scheduler = NewScheduler(s.Manager, SchedulerOptions{
		MaxLoaded:             maxLoaded,
		VRAMHeadroomMiB:       s.vramHeadroomMiB(),
		IdleStopSeconds:       s.IdleStopSeconds,
		StartTimeout:          s.startTimeout(),
		QueueTimeoutSeconds:   s.QueueTimeoutSeconds,
		QueueMax:              s.QueueMax,
		InferenceQueueMax:     s.InferenceQueueMax,
		InferenceWaitSeconds:  s.InferenceWaitSeconds,
		MinResidencySeconds:   s.MinResidencySeconds,
		StarvationSeconds:     s.StarvationSeconds,
		SwitchCooldownSeconds: s.SwitchCooldownSeconds,
		CPUDisabled:           s.CPUFallback == "disabled",
		Inventory:             s.inventory,
		Inspect:               s.inspectBundleCached,
		Notify:                s.residentEvent,
		Protected:             s.policies().isProtectedRef,
	})
	if s.idleStopOverride {
		// NewScheduler maps the zero value to the 600 s default; a stored 0
		// override means "disabled", so apply it after construction.
		s.Scheduler.SetIdleStopSeconds(s.IdleStopSeconds)
	}
}

func (s *Server) residentEvent(event string, data map[string]any) {
	if event == "" {
		return
	}
	serverLogf("resident %s %v", event, data)
	level := "info"
	kind := "scheduler"
	switch event {
	case "resident_start_failed", "resident_start_timeout", "resident_cycle_timeout", "resident_stop_timeout":
		level, kind = "error", "resource"
	case "resident_stopped":
		level, kind = "info", "scheduler"
	}
	model := ""
	if data != nil {
		if m, ok := data["model"].(string); ok {
			model = m
		}
	}
	s.recordDiagnostic(DiagnosticEvent{
		Level: level, Kind: kind, Event: event, Model: model,
		Message: "scheduler event: " + event,
		Details: map[string]any{"data": data},
	})
	s.invalidateWSSnapshots()
	s.broadcastWS(map[string]any{"type": "resident", "event": event, "data": data})
}

// startTimeout is the effective budget for one model start: the configured
// resident_start_timeout_seconds, or the 120 s default.
func (s *Server) startTimeout() time.Duration {
	if s.ResidentStartTimeoutSeconds > 0 {
		return time.Duration(s.ResidentStartTimeoutSeconds) * time.Second
	}
	return defaultStartTimeout
}

func (s *Server) Handler() http.Handler {
	s.bindPolicyProtection()
	s.bindJobDiagnostics()
	mux := http.NewServeMux()
	// Unauthenticated service endpoints.
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /docs", s.apiDocs)
	mux.HandleFunc("GET /openapi.yaml", s.openapi)

	// Data plane: OpenAI-compatible gateway. Applications and the desktop use
	// only these routes for inference; they never see child serve endpoints.
	mux.HandleFunc("GET /v1/models", s.gatewayModels)
	mux.HandleFunc("GET /v1/models/{id...}", s.gatewayModel)
	for path, route := range gatewayJSONRoutes {
		mux.HandleFunc("POST "+path, s.withAnalytics(s.gatewayJSONHandler(route.Capability, route.Upstream)))
	}
	for path, route := range gatewayMultipartRoutes {
		mux.HandleFunc("POST "+path, s.withAnalytics(s.gatewayMultipartHandler(route.Capability, route.Upstream)))
	}
	mux.HandleFunc("GET /v1/realtime", s.withAnalytics(s.serveRealtime))
	// Standard response job routes, selected with ?model= like video jobs.
	mux.HandleFunc("GET /v1/responses/{id}", s.gatewayResponse)
	mux.HandleFunc("DELETE /v1/responses/{id}", s.gatewayResponse)
	mux.HandleFunc("POST /v1/responses/{id}/cancel", s.gatewayResponseCancel)
	// Standard job routes (videos, audios, music). The model that owns the job
	// is selected with ?model=<model> because these requests have no JSON body.
	for path, capability := range gatewayJobCollections {
		mux.HandleFunc("GET "+path, s.gatewayJobList(capability, path))
		mux.HandleFunc("GET "+path+"/{id}", s.gatewayJob(capability))
		mux.HandleFunc("DELETE "+path+"/{id}", s.gatewayJob(capability))
		mux.HandleFunc("GET "+path+"/{id}/content", s.gatewayJob(capability))
	}
	// Custom bundle-owned routes. ServeMux prefers the more specific host
	// routes above; only undefined /v1/* paths reach this handler.
	mux.HandleFunc("/v1/", s.withAnalytics(s.gatewayCustom))

	// Control plane: management API. Resident start/stop stays internal; these
	// routes configure disk state, applications, telemetry, and jobs.
	mux.HandleFunc("GET /api/v1/version", s.version)
	mux.HandleFunc("GET /api/v1/system", s.system)
	mux.HandleFunc("GET /api/v1/logs", s.logs)
	mux.HandleFunc("GET /api/v1/logs/download", s.downloadLogs)
	mux.HandleFunc("POST /api/v1/auth/login", s.authLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.authLogout)
	mux.HandleFunc("GET /api/v1/auth/account", s.authAccount)
	mux.HandleFunc("PUT /api/v1/auth/password", s.authChangePassword)
	mux.HandleFunc("GET /api/v1/auth/logins", s.authLogins)
	mux.HandleFunc("GET /api/v1/diagnostics/events", s.diagnosticEvents)
	mux.HandleFunc("GET /api/v1/diagnostics/report", s.diagnosticReport)
	mux.HandleFunc("GET /api/v1/models", s.models)
	mux.HandleFunc("GET /api/v1/catalog", s.catalogRepos)
	mux.HandleFunc("GET /api/v1/catalog/tags", s.catalogTags)
	mux.HandleFunc("GET /api/v1/catalog/{namespace}/{model...}", s.catalogModel)
	mux.HandleFunc("GET /api/v1/storage", s.storage)
	mux.HandleFunc("GET /api/v1/settings", s.getSettings)
	mux.HandleFunc("PATCH /api/v1/settings", s.patchSettings)
	mux.HandleFunc("GET /api/v1/resources", s.resources)
	mux.HandleFunc("GET /api/v1/devices", s.devices)
	mux.HandleFunc("GET /api/v1/device-info", s.deviceInfo)
	mux.HandleFunc("GET /api/v1/access/capabilities", s.accessCapabilities)
	mux.HandleFunc("POST /api/v1/access/check", s.accessCheck)
	mux.HandleFunc("GET /api/v1/scheduler", s.scheduler)
	mux.HandleFunc("GET /api/v1/gpu", s.gpuStatus)
	mux.HandleFunc("GET /api/v1/gpu/history", s.gpuHistory)
	mux.HandleFunc("GET /api/v1/system/history", s.gpuHistory)
	mux.HandleFunc("GET /api/v1/metrics/summary", s.metricsSummary)
	mux.HandleFunc("GET /api/v1/metrics/timeseries", s.metricsTimeseries)
	mux.HandleFunc("GET /api/v1/metrics/apps", s.metricsApps)
	mux.HandleFunc("GET /api/v1/metrics/categories", s.metricsCategories)
	mux.HandleFunc("GET /api/v1/metrics/outcomes", s.metricsOutcomes)
	mux.HandleFunc("GET /api/v1/requests", s.requestRecords)
	mux.HandleFunc("GET /api/v1/requests/{id}", s.requestDetail)
	mux.HandleFunc("GET /api/v1/ws", s.ws)
	mux.HandleFunc("GET /api/v1/jobs", s.jobList)
	mux.HandleFunc("GET /api/v1/jobs/{id}", s.job)
	mux.HandleFunc("GET /api/v1/jobs/{id}/events", s.jobEvents)
	mux.HandleFunc("POST /api/v1/jobs/{id}/cancel", s.cancelJob)
	mux.HandleFunc("POST /api/v1/jobs/{id}/retry", s.retryJob)
	mux.HandleFunc("POST /api/v1/models/preload", s.preloadModel)
	mux.HandleFunc("POST /api/v1/models/unload", s.unloadModel)
	mux.HandleFunc("GET /api/v1/models/policy", s.modelPolicy)
	mux.HandleFunc("PUT /api/v1/models/policy", s.setModelPolicy)
	mux.HandleFunc("POST /api/v1/models/warm", s.warmModel)
	mux.HandleFunc("POST /api/v1/models/release", s.releaseModel)
	mux.HandleFunc("GET /api/v1/models/options", s.getModelOptions)
	mux.HandleFunc("PUT /api/v1/models/options", s.putModelOptions)
	mux.HandleFunc("DELETE /api/v1/models/options", s.deleteModelOptions)
	mux.HandleFunc("POST /api/v1/models/clean", s.cleanModels)
	mux.HandleFunc("POST /api/v1/storage/clean", s.cleanStorage)
	mux.HandleFunc("GET /api/v1/apps", s.appList)
	mux.HandleFunc("GET /api/v1/apps/installed", s.appInstalled)
	mux.HandleFunc("GET /api/v1/apps/{name}", s.appManifest)
	mux.HandleFunc("GET /api/v1/apps/{name}/status", s.appStatus)
	mux.HandleFunc("POST /api/v1/apps/{name}/install", s.appInstall)
	mux.HandleFunc("POST /api/v1/apps/{name}/prepare", s.appPrepare)
	mux.HandleFunc("POST /api/v1/apps/{name}/setup", s.appSetup)
	mux.HandleFunc("DELETE /api/v1/apps/{name}", s.appUninstall)

	// Local console assets.
	mux.HandleFunc("GET /ui/", s.ui)
	mux.HandleFunc("GET /console/", s.console)
	// Exact root only: a bare "GET /" is a subtree pattern and would swallow
	// unknown paths (turning POST typos into 405 instead of 404).
	mux.HandleFunc("GET /{$}", s.ui)
	return s.logRequests(s.authorize(mux))
}

// authEnabled reports whether any API authentication (static token or login
// sessions) is active.
func (s *Server) authEnabled() bool {
	return strings.TrimSpace(s.Token) != "" || s.ManagementAuth
}

func (s *Server) authorize(next http.Handler) http.Handler {
	if s.ManagementAuth {
		return s.authorizeSessions(next)
	}
	if s.Token == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" || r.URL.Path == "/" || r.URL.Path == "/docs" || r.URL.Path == "/openapi.yaml" || isUIAsset(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		token := r.Header.Get("Authorization")
		if token == "Bearer "+s.Token || r.Header.Get("X-Flashcli-Token") == s.Token {
			next.ServeHTTP(w, r)
			return
		}
		// Browser WebSocket clients cannot set headers; allow a query token.
		if r.URL.Path == "/api/v1/ws" && r.URL.Query().Get("token") == s.Token {
			next.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
	})
}

// authorizeSessions enforces login sessions on the management API. /v1/* AI
// routes keep the optional static --token check (401); service pages and
// assets stay open.
func (s *Server) authorizeSessions(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/api/v1" || strings.HasPrefix(path, "/api/v1/"):
			if !managementAuthExempt(r) && !s.checkManagementAuth(w, r) {
				return
			}
		case path == "/v1" || strings.HasPrefix(path, "/v1/"):
			if s.Token != "" {
				token := r.Header.Get("Authorization")
				if token != "Bearer "+s.Token && r.Header.Get("X-Flashcli-Token") != s.Token {
					writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// shutdownBudget bounds the graceful stop. systemd's default TimeoutStopSec is
// 90 s; the budget leaves room for the child stop escalation (15 s per model)
// so the daemon always exits on its own terms.
const shutdownBudget = 45 * time.Second

func (s *Server) Run(ctx context.Context) error {
	// Persist the service log (API calls, job steps, scripts) so a restart
	// still shows earlier activity. Release the handle when Run returns so
	// Windows can remove/rotate the file and tests can clean their temp dirs.
	InitLogFile(filepath.Join(paths.Home(), "logs", "flashserver.log"))
	defer InitLogFile("")
	// Keep standard-library logs (device identity, manager persistence, panics
	// recovered by handlers) in the same persisted file the console shows.
	log.SetOutput(LogWriter())
	log.SetFlags(log.LstdFlags)
	if f := LogFileHandle(); f != nil {
		// Unhandled panics and fatal runtime errors bypass the log package and
		// only reach stderr (journald). Dup them into the same file so a crash
		// leaves a record next to the activity that caused it.
		if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
			log.Printf("crash log: %v", err)
		}
	}
	// SetCrashOutput duplicates the descriptor; release it before closing the
	// log file so Windows can remove/rotate the file after Run returns.
	defer func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) }()
	s.startGPUHistory(ctx)
	s.reconcilePreloads(ctx)
	s.ensureDeviceIdentity(ctx)
	go s.reportDevice(ctx)
	if s.Scheduler != nil {
		s.Scheduler.Start(ctx)
	}
	go s.forwardJobs(ctx)
	// Go treats the IPv4 wildcard 0.0.0.0 as a wildcard and may bind a
	// dual-stack socket. Windows' WSL localhost relay then exposes only ::1,
	// so explicit 127.0.0.1 clients fail. Pin the socket family to the
	// configured wildcard.
	network := "tcp"
	if host, _, err := net.SplitHostPort(s.Addr); err == nil {
		switch host {
		case "0.0.0.0":
			network = "tcp4"
		case "::", "[::]":
			network = "tcp6"
		}
	}
	ln, err := net.Listen(network, s.Addr)
	if err != nil {
		return listenError(s.Addr, err)
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveErr := make(chan error, 1)
	s.logSchedulerConfig()
	go func() { serveErr <- srv.Serve(ln) }()
	log.Printf("flashserver %s listening on http://%s", version.Version, ln.Addr())

	// Run the stop sequence here, synchronously, instead of in a goroutine that
	// races this return: Serve releases as soon as Shutdown is called, so a
	// goroutine-based shutdown let the process exit before the scheduler and the
	// manager had stopped their model children (they were then orphaned and
	// SIGKILLed by systemd).
	var runErr error
	select {
	case <-ctx.Done():
		log.Printf("shutdown: stopping")
	case runErr = <-serveErr:
		log.Printf("shutdown: http server stopped: %v", runErr)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownBudget)
	defer cancel()
	s.stop(shutdownCtx, srv)

	if runErr == nil {
		// Shutdown() makes Serve return http.ErrServerClosed; drain it so the
		// goroutine finishes instead of leaking.
		<-serveErr
	}
	if errors.Is(runErr, http.ErrServerClosed) {
		return nil
	}
	return runErr
}

// stop tears the daemon down in order and records each phase: HTTP first (no
// new requests), then in-flight starts, then resident model processes. Every
// phase is bounded by ctx.
func (s *Server) stop(ctx context.Context, srv *http.Server) {
	started := time.Now()
	if srv != nil {
		t := time.Now()
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("shutdown: http: %v", err)
		} else {
			log.Printf("shutdown: http stopped in %s", time.Since(t).Round(time.Millisecond))
		}
	}
	if s.Scheduler != nil {
		t := time.Now()
		cancelled := s.Scheduler.Shutdown(ctx)
		log.Printf("shutdown: scheduler stopped %d starting model(s) in %s",
			cancelled, time.Since(t).Round(time.Millisecond))
	}
	if s.Manager != nil {
		t := time.Now()
		stopped, failed := s.Manager.CloseWithCount(ctx)
		log.Printf("shutdown: %d model process(es) stopped, %d failed, in %s",
			stopped, failed, time.Since(t).Round(time.Millisecond))
	}
	s.closeAnalytics()
	s.closeAuth()
	log.Printf("shutdown: complete in %s", time.Since(started).Round(time.Millisecond))
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": version.Version})
}

// listenError explains a failed bind, which otherwise only reaches the service
// journal as "bind: address already in use".
func listenError(addr string, err error) error {
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("listen %s: %w (port is already in use; stop the other process or set \"addr\" in /etc/flashserver/config.json to a free port)", addr, err)
	}
	return errs.Wrap("listen "+addr, err)
}

func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"version": version.Version})
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	var models []modelview.Model
	if s.Source != nil {
		var err error
		models, err = s.Source.Models(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models": s.modelViews(r.Context(), models),
		"loaded": s.loadedWithStats(r.Context()),
	})
}

func (s *Server) loaded() []InstanceInfo {
	if s.Manager == nil {
		return []InstanceInfo{}
	}
	return s.Manager.List()
}

func (s *Server) resources(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"gpu": []any{}, "loaded": s.loadedWithStats(r.Context())}
	if s.Manager != nil {
		loadedCount, maxLoaded := s.Manager.Slots()
		out["loaded_count"] = loadedCount
		out["max_loaded"] = maxLoaded
	}
	if s.GPU != nil {
		devices, err := s.GPU(r.Context())
		if err != nil {
			out["gpu_error"] = err.Error()
		} else {
			out["gpu"] = devices
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) gpuStatus(w http.ResponseWriter, r *http.Request) {
	if s.GPU == nil {
		writeJSON(w, http.StatusOK, map[string]any{"devices": []any{}, "processes": []any{}})
		return
	}
	devices, err := s.GPU(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices, "processes": s.gpuProcesses(r.Context())})
}

func (s *Server) storage(w http.ResponseWriter, r *http.Request) {
	areas, err := s.Source.Storage(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"areas": areas})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": err.Error()})
}
