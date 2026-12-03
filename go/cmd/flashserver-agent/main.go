// Command flashserver-agent is the resident local control plane for a shared
// flashserver runtime. It exposes a loopback JSON/SSE API and delegates service
// lifecycle to systemd (Linux) or WSL + systemd (Windows).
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
	"strconv"
	"strings"
	"syscall"
	"time"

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
	StartedAt time.Time `json:"started_at"`
}

func main() {
	var (
		listen        = flag.String("listen", "127.0.0.1:0", "loopback listen address")
		controlPath   = flag.String("control-file", "", "control endpoint file (default: platform state dir)")
		controlMode   = flag.String("control-file-mode", "0644", "control endpoint file mode (0600/0640/0644)")
		controlGroup  = flag.String("control-file-group", "", "control endpoint file group (Linux only)")
		service       = flag.String("service", "flashserver", "systemd service name")
		distro        = flag.String("distro", "flashserver_ubuntu", "WSL distribution (Windows only)")
		apiURL        = flag.String("api-url", "http://127.0.0.1:8790", "flashserver API base URL for health checks")
		apiToken      = flag.String("api-token", "", "optional flashserver API token for health checks")
		token         = flag.String("token", "", "control API token (generated when empty)")
		minCompatible = flag.String("min-compatible", "", "minimum compatible runtime version")
		lockPath      = flag.String("lock-file", "", "cross-process runtime lock (default: FLASHCLI_HOME/runtime.lock)")
		setupBin      = flag.String("setup-bin", "", "flashserver-setup executable (default: sibling of this binary)")
		installBinDir = flag.String("install-bin-dir", "", "asset directory passed to flashserver-setup --bin-dir")
		prefix        = flag.String("prefix", "", "installation prefix passed to flashserver-setup")
		home          = flag.String("home", "", "FLASHCLI_HOME passed to flashserver-setup")
		user          = flag.String("user", "", "service user passed to flashserver-setup")
		configPath    = flag.String("config", "", "flashserver config path passed to flashserver-setup")
		addr          = flag.String("addr", "", "flashserver API address passed to flashserver-setup")
		releaseBase   = flag.String("release-base", "", "release asset base URL passed to flashserver-setup")
		releaseAPI    = flag.String("release-api", "", "release API URL passed to flashserver-setup")
		healthTimeout = flag.Duration("health-timeout", 30*time.Second, "maximum time to wait for a lifecycle operation")
		pollInterval  = flag.Duration("poll-interval", 250*time.Millisecond, "status poll interval")
		showVersion   = flag.Bool("version", false, "print version")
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

	adapter := runtimecontrol.NewAdapter(*service, *distro)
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
		// install; install/upgrade will report NOT_INSTALLED/UPGRADE_UNSUPPORTED.
		log.Printf("warn: setup binary %s not found; install/upgrade disabled", setup)
	} else {
		operator = &runtimecontrol.SetupOperator{
			SetupPath: setup,
			BaseArgs:  setupBaseArgs(*installBinDir, *prefix, *home, *user, *configPath, *addr, *releaseBase, *releaseAPI, lock != ""),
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
		StartedAt: time.Now().UTC(),
	}, mode, *controlGroup); err != nil {
		log.Printf("warn: write control file %s: %v", path, err)
	} else {
		log.Printf("control endpoint: %s (token file: %s)", url, path)
	}

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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

// setupBaseArgs forwards the Agent's install layout to flashserver-setup. It
// deliberately omits --agent: the Agent is already running and must not
// replace itself during a runtime install/upgrade.
func setupBaseArgs(binDir, prefix, home, user, configPath, addr, releaseBase, releaseAPI string, noLock bool) []string {
	var args []string
	if noLock {
		// The Agent already holds the cross-process lock for this operation.
		args = append(args, "--no-lock")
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
	add("--release-base", releaseBase)
	add("--release-api", releaseAPI)
	return args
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
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "0644"
	}
	n, err := strconv.ParseUint(raw, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid --control-file-mode %q: use an octal mode", raw)
	}
	mode := os.FileMode(n)
	switch mode {
	case 0o600, 0o640, 0o644:
		return mode, nil
	default:
		return 0, fmt.Errorf("unsupported --control-file-mode %s; use 0600, 0640, or 0644", raw)
	}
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
