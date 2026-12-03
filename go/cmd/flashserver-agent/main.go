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
	"syscall"
	"time"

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
		service       = flag.String("service", "flashserver", "systemd service name")
		distro        = flag.String("distro", "flashserver_ubuntu", "WSL distribution (Windows only)")
		apiURL        = flag.String("api-url", "http://127.0.0.1:8790", "flashserver API base URL for health checks")
		apiToken      = flag.String("api-token", "", "optional flashserver API token for health checks")
		token         = flag.String("token", "", "control API token (generated when empty)")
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

	adapter := runtimecontrol.NewAdapter(*service, *distro)
	srv := runtimecontrol.New(runtimecontrol.Options{
		Adapter:       adapter,
		Service:       *service,
		Version:       version.Version,
		APIURL:        *apiURL,
		APIToken:      *apiToken,
		Token:         ctlToken,
		HealthTimeout: *healthTimeout,
		PollInterval:  *pollInterval,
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
	}); err != nil {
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

func writeControlFile(path string, c controlFile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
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
