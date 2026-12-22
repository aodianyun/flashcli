// Command flashserver-agent is the resident local control plane for a shared
// flashserver runtime. It exposes a loopback JSON/SSE API and delegates service
// lifecycle to systemd (Linux), native Windows, or WSL + systemd.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/aodianyun/flashcli/go/internal/controlfile"
	"github.com/aodianyun/flashcli/go/internal/lockfile"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/runtimecontrol"
	"github.com/aodianyun/flashcli/go/internal/version"
)

type controlFile struct {
	Schema    int       `json:"schema"`
	URL       string    `json:"control_url"`
	Token     string    `json:"token"`
	PID       int       `json:"pid"`
	Version   string    `json:"version"`
	Backend   string    `json:"backend,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

func main() {
	var (
		listen         = flag.String("listen", "127.0.0.1:0", "loopback listen address")
		controlPath    = flag.String("control-file", "", "control endpoint file (default: platform state dir)")
		controlMode    = flag.String("control-file-mode", "0640", "control endpoint file mode (0600/0640/0644)")
		controlGroup   = flag.String("control-file-group", "", "control endpoint file group (Linux only)")
		service        = flag.String("service", "flashserver", "systemd service name")
		backend        = flag.String("backend", "auto", "runtime backend: auto, native, or wsl")
		flashserverBin = flag.String("flashserver-bin", "", "native flashserver executable (Windows native backend)")
		stateDir       = flag.String("state-dir", "", "native adapter state directory (default: control file directory)")
		distro         = flag.String("distro", "", "WSL distribution (Windows WSL backend; default flashserver_ubuntu)")
		apiURL         = flag.String("api-url", "http://127.0.0.1:8790", "flashserver API base URL for health checks")
		apiToken       = flag.String("api-token", "", "optional flashserver API token for health checks")
		token          = flag.String("token", "", "control API token (generated when empty)")
		minCompatible  = flag.String("min-compatible", "", "minimum compatible runtime version")
		lockPath       = flag.String("lock-file", "", "cross-process runtime lock (default: FLASHCLI_HOME/runtime.lock)")
		setupBin       = flag.String("setup-bin", "", "flashserver-setup executable (default: sibling of this binary)")
		installBinDir  = flag.String("install-bin-dir", "", "asset directory passed to flashserver-setup --bin-dir")
		prefix         = flag.String("prefix", "", "installation prefix passed to flashserver-setup")
		home           = flag.String("home", "", "FLASHCLI_HOME passed to flashserver-setup")
		user           = flag.String("user", "", "service user passed to flashserver-setup")
		configPath     = flag.String("config", "", "flashserver config path passed to flashserver-setup")
		addr           = flag.String("addr", "", "flashserver API address passed to flashserver-setup")
		healthTimeout  = flag.Duration("health-timeout", 30*time.Second, "maximum time to wait for a lifecycle operation")
		pollInterval   = flag.Duration("poll-interval", 250*time.Millisecond, "status poll interval")
		showVersion    = flag.Bool("version", false, "print version")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(version.Version)
		return
	}

	ctlToken := *token
	if ctlToken == "" {
		ctlToken = randomToken()
	}
	path := *controlPath
	if path == "" {
		path = defaultControlPath()
	}
	mode, err := parseControlMode(*controlMode)
	if err != nil {
		log.Fatalf("%v", err)
	}
	if err := validateLoopback(*listen); err != nil {
		log.Fatalf("%v", err)
	}
	// The Windows logon wrapper can start more than once (manual start, logon
	// entry, or a leftover second wrapper). Only one Agent may own the control
	// endpoint and the daemon; a later process must exit instead of overwriting
	// control.json and racing lifecycle operations.
	releaseAgent, err := acquireAgentInstanceLock(path)
	if err != nil {
		log.Fatalf("another flashserver-agent is already running for %s: %v", path, err)
	}
	defer releaseAgent()

	resolvedBackend := strings.TrimSpace(*backend)
	if resolvedBackend == "" || resolvedBackend == "auto" {
		if runtime.GOOS == "windows" && strings.TrimSpace(*distro) != "" {
			resolvedBackend = "wsl"
		} else {
			resolvedBackend = "native"
		}
	}
	var adapter runtimecontrol.Adapter
	switch resolvedBackend {
	case "wsl":
		if runtime.GOOS != "windows" {
			log.Fatalf("wsl backend is only available on Windows")
		}
		wslDistro := strings.TrimSpace(*distro)
		if wslDistro == "" {
			wslDistro = "flashserver_ubuntu"
		}
		adapter = runtimecontrol.NewAdapter(*service, wslDistro)
	case "native":
		if runtime.GOOS == "windows" {
			dir := strings.TrimSpace(*stateDir)
			if dir == "" {
				dir = filepath.Dir(path)
			}
			bin := strings.TrimSpace(*flashserverBin)
			if bin == "" {
				bin = defaultFlashserverPath()
			}
			native, err := runtimecontrol.NewNativeAdapter(runtimecontrol.NativeAdapterOptions{
				Service:        *service,
				FlashserverBin: bin,
				ConfigPath:     *configPath,
				StateDir:       dir,
				Home:           *home,
			})
			if err != nil {
				log.Fatalf("native Windows adapter: %v", err)
			}
			adapter = native
		} else {
			adapter = runtimecontrol.NewAdapter(*service, *distro)
		}
	default:
		log.Fatalf("unknown backend %q (use auto, native, or wsl)", resolvedBackend)
	}
	setup := *setupBin
	if setup == "" {
		setup = defaultSetupPath()
	}
	lock := *lockPath
	if lock == "" {
		lock = filepath.Join(paths.Home(), "runtime.lock")
	}
	minVersion := *minCompatible
	if minVersion == "" {
		minVersion = version.MinCompatible
	}
	var operator runtimecontrol.Operator
	if _, err := os.Stat(setup); err != nil {
		// Keep the Agent usable for lifecycle operations on an existing
		// install; install will report NOT_INSTALLED/INSTALL_UNSUPPORTED.
		log.Printf("warn: setup binary %s not found; install disabled", setup)
	} else {
		operator = &runtimecontrol.SetupOperator{
			SetupPath: setup,
			BaseArgs:  setupBaseArgs(resolvedBackend, *installBinDir, *prefix, *home, *user, *configPath, *addr, lock != ""),
		}
	}
	srv := runtimecontrol.New(runtimecontrol.Options{
		Adapter:           adapter,
		Operator:          operator,
		Service:           *service,
		Version:           version.Version,
		MinCompatible:     minVersion,
		APIURL:            *apiURL,
		APIToken:          *apiToken,
		Token:             ctlToken,
		HealthTimeout:     *healthTimeout,
		PollInterval:      *pollInterval,
		HeartbeatInterval: 15 * time.Second,
		LockPath:          lock,
	})

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("listen %s: %v", *listen, err)
	}
	url := "http://" + ln.Addr().String()
	if err := writeControlFile(path, controlFile{
		Schema:    1,
		URL:       url,
		Token:     ctlToken,
		PID:       os.Getpid(),
		Version:   version.Version,
		Backend:   resolvedBackend,
		StartedAt: time.Now().UTC(),
	}, mode, *controlGroup); err != nil {
		// Without the endpoint file no host can discover the random port or
		// token; keeping a half-working Agent would be silently unreachable.
		log.Fatalf("write control file %s: %v", path, err)
	}
	log.Printf("control endpoint: %s (token file: %s)", url, path)

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()
	if starter, ok := adapter.(interface{ StartIfEnabled(context.Context) error }); ok {
		go func() {
			startCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := starter.StartIfEnabled(startCtx); err != nil {
				log.Printf("autostart flashserver: %v", err)
			}
		}()
	}
	// Type=notify units wait for READY=1; the listener and the control file are
	// already up, so clients can connect as soon as systemd reports started.
	if err := notifyReady(); err != nil {
		log.Printf("notify ready: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startWatchdog(ctx)
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("control server stopped: %v", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	removeOwnControlFile(path)
}

// startWatchdog keeps a systemd WatchdogSec unit alive. A hung Agent stops
// sending WATCHDOG=1, so systemd kills and restarts it instead of leaving a
// half-dead control plane behind.
func startWatchdog(ctx context.Context) {
	interval := watchdogInterval()
	if interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		warned := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := notifySystemd("WATCHDOG=1\n"); err != nil && !warned {
					log.Printf("watchdog notify: %v", err)
					warned = true
				}
			}
		}
	}()
}

// defaultSetupPath resolves flashserver-setup next to the agent binary.
func defaultSetupPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "flashserver-setup"
	}
	name := "flashserver-setup"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(exe), name)
}

func defaultFlashserverPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "flashserver.exe"
	}
	return filepath.Join(filepath.Dir(exe), "flashserver.exe")
}

// setupBaseArgs forwards the Agent's install layout to flashserver-setup. It
// deliberately omits --agent and marks the invocation Agent-managed: the Agent
// is already running and must not replace itself during a runtime install.
func setupBaseArgs(backend, binDir, prefix, home, user, configPath, addr string, noLock bool) []string {
	args := []string{"--agent-managed"}
	if noLock {
		// The Agent already holds the cross-process lock for this operation.
		args = append(args, "--no-lock")
	}
	if strings.TrimSpace(backend) != "" {
		args = append(args, "--backend", backend)
	}
	add := func(flagName, value string) {
		if value = strings.TrimSpace(value); value != "" {
			args = append(args, flagName, value)
		}
	}
	add("--bin-dir", binDir)
	add("--prefix", prefix)
	add("--home", home)
	add("--user", user)
	add("--config", configPath)
	add("--addr", addr)
	return args
}

// acquireAgentInstanceLock holds a per-control-endpoint process lock for the
// lifetime of the Agent. The lockfile package treats a dead PID as stale, so a
// crashed Agent does not permanently block a restart.
func acquireAgentInstanceLock(controlPath string) (func(), error) {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	lock, err := lockfile.Acquire(ctx, filepath.Join(filepath.Dir(controlPath), "agent.instance.lock"), 2*time.Hour)
	if err != nil {
		return nil, err
	}
	return lock.Release, nil
}

func defaultControlPath() string {
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/run"); err == nil {
			return filepath.Join("/run", "flashcli", "control.json")
		}
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "flashcli", "control.json")
}

func writeControlFile(path string, c controlFile, mode os.FileMode, group string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	if group != "" {
		if err := chownGroup(tmp, group); err != nil {
			return fmt.Errorf("chgrp %s: %w", group, err)
		}
	}
	return os.Rename(tmp, path)
}

// parseControlMode accepts the three supported endpoint permissions. Rejecting
// group/world-writable modes keeps the bearer token from being modified.
func parseControlMode(raw string) (os.FileMode, error) {
	return controlfile.ParseMode(raw)
}

// validateLoopback refuses to expose the control plane on a network interface.
func validateLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid --listen %q: %w", addr, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		return fmt.Errorf("control plane must bind loopback, got %q", addr)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("control plane must bind loopback, got %q", addr)
	}
	return nil
}

func removeOwnControlFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var c controlFile
	if err := json.Unmarshal(data, &c); err != nil {
		return
	}
	if c.PID == os.Getpid() {
		_ = os.Remove(path)
	}
}

func randomToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("pid-%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
