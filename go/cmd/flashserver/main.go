package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"

	"github.com/aodianyun/flashcli/go/internal/mirror"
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
		LogDir: *logDir, MaxLoaded: *maxLoaded,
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
		// 监听127.0.0.1的话，外部无法访问, 而我开发环境下flashserver和flashcli-desktop不在同机器上，所以这里监听所有地址
		// 可能存在安全问题? 内网机器都在防火墙或路由器后面, 8790端口也不对外开放, 所以应该没问题,
		// 但是如果flashserver部署在公网机器上, 就可能存在安全问题, 需要配置安全策略
		cfg.Addr = ":8790"
	}
	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid config: %v", err)
	}
	// Apply ~/.flashcli/mirror.env (or install.sh --mirror defaults) before any
	// bundle/weight download uses PIP_INDEX_URL / HF_ENDPOINT.
	mirror.Apply()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.SetOutput(io.MultiWriter(os.Stderr, server.LogSink()))
	if err := server.NewFromConfig(cfg).Run(ctx); err != nil {
		log.Fatal(err)
	}
}

func mergeConfig(base, override server.Config) server.Config {
	if override.Addr != "" {
		base.Addr = override.Addr
	}
	if override.Token != "" {
		base.Token = override.Token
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
