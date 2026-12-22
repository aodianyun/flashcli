package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"

	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/progress"
	"github.com/aodianyun/flashcli/go/internal/server"
	"github.com/aodianyun/flashcli/go/internal/version"
)

func main() {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("panic: %v\n%s", recovered, debug.Stack())
			os.Exit(1)
		}
	}()
	configPath := flag.String("config", "", "JSON config file")
	addr := flag.String("addr", "", "HTTP listen address (default 127.0.0.1:8790)")
	token := flag.String("token", "", "local API token")
	licenseCode := flag.String("license-code", "", "FlashHub license code for this device (optional)")
	flashcliBin := flag.String("flashcli-bin", "", "path to flashcli binary")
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
		Addr: *addr, Token: *token, FlashcliBin: *flashcliBin, PublicHost: *publicHost,
		LogDir: *logDir, MaxLoaded: *maxLoaded, LicenseCode: *licenseCode,
	}
	if *configPath != "" {
		loaded, err := server.LoadConfig(*configPath)
		if err != nil {
			log.Fatalf("load config: %v", err)
		}
		cfg = mergeConfig(loaded, cfg)
	}
	if cfg.FlashcliBin == "" {
		cfg.FlashcliBin = defaultFlashcliBin()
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
	if override.LicenseCode != "" {
		base.LicenseCode = override.LicenseCode
	}
	if override.FlashcliBin != "" {
		base.FlashcliBin = override.FlashcliBin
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

func defaultFlashcliBin() string {
	if v := os.Getenv("FLASHCLI_BIN"); v != "" {
		return v
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	name := "flashcli"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	candidate := filepath.Join(filepath.Dir(exe), name)
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return ""
}
