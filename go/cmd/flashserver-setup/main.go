package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/setup"
	"github.com/aodianyun/flashcli/go/internal/version"
)

func main() {
	os.Exit(runArgs(os.Args[1:]))
}

func runArgs(argv []string) int {
	action, args := splitAction(argv)
	if action == "" {
		// A mistyped subcommand must not fall through to an install (which
		// would also drop any flags after it).
		fmt.Fprintf(os.Stderr, "error: unknown command %q (use install, repair, upgrade, upgrade-agent, or uninstall)\n", args[0])
		return 2
	}
	var opts setup.Options
	opts.Action = action
	// Report bad flags instead of exiting from inside the flag package so the
	// caller still gets a stable exit code and an error line.
	flag.CommandLine.Init(os.Args[0], flag.ContinueOnError)
	flag.StringVar(&opts.Backend, "backend", "auto", "backend: auto, native, or wsl")
	flag.BoolVar(&opts.DryRun, "dry-run", false, "print the installation plan and commands without changing the host")
	flag.BoolVar(&opts.CheckAssets, "check-assets", false, "verify local payload assets and exit")
	flag.StringVar(&opts.BinDir, "bin-dir", "", "directory containing flashcli and flashserver binaries")
	flag.StringVar(&opts.Prefix, "prefix", "/usr/local", "installation prefix")
	flag.StringVar(&opts.Home, "home", "", "FLASHCLI_HOME for the service")
	flag.StringVar(&opts.User, "user", "", "service user")
	flag.StringVar(&opts.Distro, "distro", "flashserver_ubuntu", "WSL distribution")
	flag.StringVar(&opts.Addr, "addr", "127.0.0.1:8790", "flashserver listen address")
	flag.StringVar(&opts.Token, "token", "", "local API token (generated when omitted)")
	flag.StringVar(&opts.ServiceName, "service-name", "flashserver", "service name")
	flag.StringVar(&opts.ConfigPath, "config", "/etc/flashserver/config.json", "flashserver config path")
	flag.BoolVar(&opts.NoService, "no-service", false, "install binaries/config only; do not install or start a service")
	flag.BoolVar(&opts.Agent, "agent", false, "install the local control-plane agent alongside the runtime")
	flag.StringVar(&opts.AgentServiceName, "agent-service-name", "flashserver-agent", "agent service name")
	flag.StringVar(&opts.AgentListen, "agent-listen", "127.0.0.1:0", "agent loopback listen address")
	flag.StringVar(&opts.AgentControlFile, "agent-control-file", "/run/flashcli/control.json", "agent control endpoint file")
	flag.StringVar(&opts.AgentControlFileMode, "agent-control-file-mode", "0644", "agent control endpoint file mode (0600/0640/0644)")
	flag.StringVar(&opts.AgentControlFileGroup, "agent-control-file-group", "", "agent control endpoint file group (Linux only)")
	flag.StringVar(&opts.AgentAPIURL, "agent-api-url", "", "flashserver API URL used by the agent for health checks")
	flag.StringVar(&opts.MinCompatible, "min-compatible", "", "minimum compatible runtime version reported by the agent")
	flag.StringVar(&opts.LockPath, "lock-file", "", "runtime mutation lock file (default: FLASHCLI_HOME/runtime.lock)")
	flag.BoolVar(&opts.NoLock, "no-lock", false, "skip the cross-process lock (the parent Agent already holds it)")
	flag.StringVar(&opts.ReleaseVersion, "release-version", "", "release version to download (default: this setup build; dev uses latest)")
	flag.StringVar(&opts.ReleaseVersion, "target-version", "", "alias for --release-version (upgrade target)")
	flag.BoolVar(&opts.AllowDowngrade, "allow-downgrade", false, "with upgrade: allow installing an older release")
	flag.StringVar(&opts.ReleaseBase, "release-base", "", "release asset base URL")
	flag.StringVar(&opts.ReleaseAPI, "release-api", "", "release API URL")
	flag.BoolVar(&opts.Uninstall, "uninstall", false, "remove the flashserver service/config/binary (keeps model caches)")
	flag.BoolVar(&opts.Repair, "repair", false, "repair an existing install from the installed binaries")
	flag.BoolVar(&opts.UpgradeAgent, "upgrade-agent", false, "upgrade/restart only the control agent")
	flag.BoolVar(&opts.PurgeModels, "purge-models", false, "with --uninstall: also delete FLASHCLI_HOME (bundles, weights, runtimes, caches)")
	flag.BoolVar(&opts.RemoveCLI, "remove-cli", false, "with --uninstall: also delete the flashcli binary")
	flag.BoolVar(&opts.PurgeSettings, "purge-settings", false, "with --uninstall: also delete the desktop client settings")
	flag.BoolVar(&opts.PurgeDistro, "purge-distro", false, "with --uninstall (WSL): unregister the Ubuntu distro and delete its virtual disk (all data inside is lost)")
	flag.StringVar(&opts.WSLDir, "wsl-dir", "", "with --backend wsl: move the Ubuntu distro to this directory (NTFS drive)")
	flag.StringVar(&opts.DistroRootfs, "distro-rootfs", "", "with --backend wsl: import this Ubuntu rootfs tarball instead of downloading the distro")
	flag.BoolVar(&opts.StopService, "stop-service", false, "stop the service and disable auto-start")
	flag.BoolVar(&opts.StartService, "start-service", false, "enable auto-start and start the service")
	flag.BoolVar(&opts.EnableAutostart, "enable-autostart", false, "enable auto-start without starting the service")
	flag.BoolVar(&opts.DisableAutostart, "disable-autostart", false, "disable auto-start without stopping the service")
	progressPath := flag.String("progress-file", "", "write machine-readable setup progress to this file")
	showVersion := flag.Bool("version", false, "print version")
	if err := flag.CommandLine.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	// Legacy flags and subcommands both express the same intent; an explicit
	// flag wins so existing package maintainer scripts keep working.
	switch action {
	case "uninstall":
		opts.Uninstall = true
	case "repair":
		opts.Repair = true
	case "upgrade-agent":
		opts.UpgradeAgent = true
	case "upgrade", "install":
	}
	switch {
	case opts.Uninstall:
		opts.Action = "uninstall"
	case opts.UpgradeAgent:
		opts.Action = "upgrade-agent"
	case opts.Repair:
		opts.Action = "repair"
	case opts.Action == "":
		opts.Action = "install"
	}
	if *showVersion {
		fmt.Println(version.Version)
		return 0
	}
	if (opts.StopService || opts.StartService || opts.EnableAutostart || opts.DisableAutostart) && ensureElevated() {
		return 0
	}

	ctx := context.Background()
	env := setup.Detect(ctx)
	backend := setup.EffectiveBackend(env, opts.Backend)
	logFile := openSetupLog()
	if logFile != nil {
		defer logFile.Close()
		setup.SetLog(logFile)
	}
	if opts.CheckAssets {
		if err := setup.CheckAssets(env, opts, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 2
		}
		return 0
	}
	out := io.Writer(os.Stdout)
	if logFile != nil {
		out = io.MultiWriter(os.Stdout, logFile)
	}
	if *progressPath != "" {
		// The installer reads this file while setup runs. Reopen/close on
		// every write so its reader never hits a sharing lock.
		_ = os.Remove(*progressPath)
		out = io.MultiWriter(out, &appendFile{path: *progressPath})
	}
	// The heartbeat goroutine and the main setup goroutine both write here.
	out = &syncWriter{w: out}
	fmt.Fprintf(out, "flashserver-setup %s\n", version.Version)
	fmt.Fprintf(out, "System: %s/%s, WSL: %v, backend: %s\n", env.OS, env.Arch, env.WSL, backend)
	if logFile != nil {
		fmt.Fprintf(out, "Log: %s\n", logFile.Name())
	}
	fmt.Fprintln(out)
	if opts.DryRun {
		steps, err := setup.Plan(env, opts.Backend)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			if *progressPath != "" {
				fmt.Fprintf(out, "DONE 2\n")
			}
			return 2
		}
		for i, step := range steps {
			fmt.Fprintf(out, "  %d. %-16s %s\n", i+1, step.Name, step.Description)
		}
		fmt.Fprintln(out)
	}
	code := 0
	if err := setup.Run(ctx, env, opts, out); err != nil {
		fmt.Fprintf(out, "error: %v\n", err)
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		if errors.Is(err, setup.ErrRebootRequired) {
			fmt.Fprintln(out, "\nWindows must be restarted before WSL2 can be used.")
			fmt.Fprintln(out, "Restart the computer, then run Setup again to finish the installation.")
			code = 3
		} else {
			code = 2
		}
	}
	if *progressPath != "" {
		fmt.Fprintf(out, "DONE %d\n", code)
	}
	return code
}

// splitAction recognizes an optional leading subcommand while keeping the
// historical flag-only invocation (`flashserver-setup --agent`) valid.
func splitAction(args []string) (string, []string) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return "install", args
	}
	switch args[0] {
	case "install", "repair", "upgrade", "upgrade-agent", "uninstall":
		return args[0], args[1:]
	default:
		return "", args
	}
}

// appendFile writes each chunk by opening, appending and closing the file so
// another process (the installer UI) can read it at any time.
type appendFile struct {
	path string
	mu   sync.Mutex
}

// syncWriter serializes writes from the setup goroutine and its heartbeat.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

func (w *appendFile) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return len(p), nil
	}
	n, werr := f.Write(p)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return n, werr
}

// openSetupLog writes the full setup trace (including WSL/schtasks output) so
// the UI installer and support can diagnose failures. Windows keeps all
// Windows-side state under %LOCALAPPDATA%\flashcli-desktop; the Linux setup and
// flashcli continue to use $FLASHCLI_HOME/logs.
func openSetupLog() *os.File {
	dir := filepath.Join(paths.Home(), "logs")
	if state := setup.WindowsStateDir(); state != "" {
		dir = filepath.Join(state, "logs")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(dir, "setup.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	return f
}
