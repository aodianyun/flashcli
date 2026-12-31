package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime/debug"

	"github.com/aodianyun/flashcli/go/internal/cli"
	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/progress"
	"github.com/aodianyun/flashcli/go/internal/server"
	"github.com/aodianyun/flashcli/go/internal/version"
)

func main() {
	// Internal child entry used by the daemon to serve one model bundle. It is
	// intentionally undocumented: users run `flashcli serve`, while flashserver
	// re-execs itself as `flashserver modelserve ...` to isolate model processes.
	if len(os.Args) > 1 && os.Args[1] == "modelserve" {
		os.Exit(cli.RunModelserve(os.Args[2:]))
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("panic: %v\n%s", recovered, debug.Stack())
			os.Exit(1)
		}
	}()
	configPath := flag.String("config", "", "JSON config file")
	addr := flag.String("addr", "", "HTTP listen address (default 127.0.0.1:8790)")
	token := flag.String("token", "", "local API token")
	managementAuth := flag.Bool("management-auth", false, "require a login session on the management API (/api/v1/*)")
	licenseCode := flag.String("license-code", "", "FlashHub license code for this device (optional)")
	publicHost := flag.String("public-host", "", "host name returned in model endpoints")
	logDir := flag.String("log-dir", "", "directory for per-model serve logs")
	maxLoaded := flag.Int("max-loaded", 0, "maximum resident models (0 = no slot limit)")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()

	if *showVersion {
		fmt.Println(version.Version)
		return
	}

	cfg := server.Config{
		Addr: *addr, Token: *token, PublicHost: *publicHost,
		LogDir: *logDir, MaxLoaded: *maxLoaded, LicenseCode: *licenseCode,
		ManagementAuth: *managementAuth,
	}
	if *configPath != "" {
		loaded, err := server.LoadConfig(*configPath)
		if err != nil {
			log.Fatalf("load config: %v", err)
		}
		cfg = mergeConfig(loaded, cfg)
	}
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8790"
	}
	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid config: %v", err)
	}
	// Apply ~/.flashcli/mirror.env (or install.sh --mirror defaults) before any
	// bundle/weight download uses PIP_INDEX_URL / HF_ENDPOINT.
	mirror.Apply()

	log.SetOutput(server.LogWriter())
	// The daemon logs through serverLogf/the standard logger only. Job
	// progress still reaches flashserver's structured job event sink; the
	// global console progress renderer would bypass the service log contract.
	progress.SetQuiet(true)
	progress.SetOutput(server.LogWriter())
	releaseInstance, err := acquireInstanceLock()
	if err != nil {
		log.Fatal(err)
	}
	defer releaseInstance()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watch := watchSignals(cancel)
	defer watch.close()
	if err := server.NewFromConfig(cfg).Run(ctx); err != nil {
		log.Fatal(err)
	}
	// A stop that came from a signal was not requested by the service manager:
	// exit by that signal so the unit records how it ended (systemd still treats
	// SIGTERM/SIGINT as a clean exit; the unit's Restart=always is what recovers
	// an unrequested stop).
	if sig := watch.received(); sig != nil {
		exitFromSignal(sig)
	}
}

func mergeConfig(base, override server.Config) server.Config {
	if override.Addr != "" {
		base.Addr = override.Addr
	}
	if override.Token != "" {
		base.Token = override.Token
	}
	if override.ManagementAuth {
		base.ManagementAuth = true
	}
	if override.LicenseCode != "" {
		base.LicenseCode = override.LicenseCode
	}
	if override.PublicHost != "" {
		base.PublicHost = override.PublicHost
	}
	if override.LogDir != "" {
		base.LogDir = override.LogDir
	}
	if override.MaxLoaded != 0 {
		base.MaxLoaded = override.MaxLoaded
	}
	return base
}
