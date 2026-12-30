package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/aodianyun/flashcli/go/internal/controlfile"
	"github.com/aodianyun/flashcli/go/internal/lockfile"
	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/version"
)

// ErrRebootRequired reports that Windows must be restarted before WSL2 can be
// used. The setup command maps it to exit code 3 (the UI installer offers a
// restart and asks the user to run setup again).
var ErrRebootRequired = errors.New("restart required to finish enabling WSL2")

// Options controls installation.
type Options struct {
	// Action is install (default), repair, or uninstall.
	Action         string
	Backend        string
	DryRun         bool
	CheckAssets    bool
	BinDir         string
	Prefix         string
	Home           string
	User           string
	Distro         string
	DistroExplicit bool
	Addr           string
	Token          string
	ServiceName    string
	ConfigPath     string
	NoService      bool
	Repair         bool
	Uninstall      bool
	PurgeModels    bool
	RemoveCLI      bool
	PurgeSettings  bool
	PurgeDistro    bool
	WSLDir         string
	// WSLDirDefault marks a suggested GUI location, not a request to move an existing distro.
	WSLDirDefault          bool
	ResetWSLRecovery       bool
	ConfirmStoreIdle       bool
	AllowGlobalWSLShutdown bool
	CancelFile             string
	DistroRootfs           string
	StopService            bool
	StartService           bool
	EnableAutostart        bool
	DisableAutostart       bool
	// RefreshDeviceID recomputes the persistent device identity from the
	// current environment and updates only the target service when it differs.
	// PreviewDeviceID reports whether it would change without mutating anything.
	// ConfirmRefresh must be set (CLI --yes) to apply a change.
	RefreshDeviceID bool
	PreviewDeviceID bool
	ConfirmRefresh  bool
	PathEnv         string
	// Agent installs the local control plane (flashserver-agent) alongside the
	// runtime. Linux registers a systemd unit; Windows installs are handled by
	// the Windows package layer.
	Agent bool
	// AgentManaged marks a setup invocation made by the running Agent. The
	// Agent must never stop or replace itself from inside a setup process it
	// spawned; it starts the runtime after setup returns.
	AgentManaged          bool
	AgentServiceName      string
	AgentListen           string
	AgentControlFile      string
	AgentControlFileMode  string
	AgentControlFileGroup string
	AgentAPIURL           string
	// MinCompatible is forwarded to the Agent so hosts can negotiate a
	// minimum runtime version.
	MinCompatible string
	// LockPath serializes mutations with the control Agent. NoLock is used
	// when the Agent already holds the lock and invokes setup as a child.
	LockPath string
	NoLock   bool
	// DeviceID is an optional explicit WSL-injected identity. Normal setup
	// resolves the persistent Windows-side store instead; an explicit value is
	// used only when the store is missing and is then persisted.
	DeviceID string
	// HardwareVendor/Model/Serial are the Windows host's raw DMI facts. They
	// are injected into the WSL service environment because WSL's own DMI is
	// virtual-machine data. Never exposed by the public API.
	HardwareVendor string
	HardwareModel  string
	HardwareSerial string
	// LicenseCode is the optional FlashHub license code stored in the
	// flashserver config (mode 0600) and reported with the device.
	LicenseCode string
}

func cancellationErr(ctx context.Context, opts Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.CancelFile == "" {
		return nil
	}
	if _, err := os.Stat(opts.CancelFile); err == nil {
		return context.Canceled
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check setup cancellation file: %w", err)
	}
	return nil
}

// Run installs flashserver for the detected platform.
func Run(ctx context.Context, env Env, opts Options, out io.Writer) error {
	opts = normalizeOptions(env, opts)
	// Reject an unsupported mode before writing the unit/task: the Agent would
	// otherwise exit at startup after setup had already reported success.
	if _, err := controlfile.ParseMode(opts.AgentControlFileMode); err != nil {
		return err
	}
	// A dry run is a plan only. In particular, do not probe or start an
	// existing WSL distribution while resolving the product target.
	if opts.DryRun {
		// resolveDistro probes WSL and can boot the distro; --dry-run must not
		// change (or wake) the host. The CLI prints the plan separately.
		return nil
	}
	if opts.PreviewDeviceID && !opts.RefreshDeviceID {
		return errors.New("--preview requires refresh-device-id")
	}
	backend := EffectiveBackend(env, opts.Backend)
	if err := guardWindowsFlavorChoice(env, backend, opts); err != nil {
		return err
	}
	if backend == "wsl" {
		opts = resolveDistro(ctx, env, opts)
	}
	// Native Windows service control delegates to the Agent API, which takes
	// the same cross-process runtime lock itself. Taking it here as well would
	// deadlock the Agent's start/stop operation.
	nativeAgentControl := env.OS == "windows" && backend == "native" &&
		(opts.StopService || opts.StartService || opts.EnableAutostart || opts.DisableAutostart || opts.RefreshDeviceID)
	if !opts.NoLock && opts.LockPath != "" && !nativeAgentControl {
		// A manual setup must not block forever behind a long Agent operation;
		// report BUSY so the caller can retry.
		lockCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		lock, err := lockfile.Acquire(lockCtx, opts.LockPath, 2*time.Hour)
		cancel()
		if err != nil {
			return fmt.Errorf("acquire runtime lock: %w", err)
		}
		defer lock.Release()
	}
	stopHeartbeat := startHeartbeat(out, 15*time.Second)
	defer stopHeartbeat()
	emitPhase(out, "preparing", 2, opts.Action)
	if opts.Uninstall {
		return uninstall(ctx, env, opts, out)
	}
	if opts.ResetWSLRecovery {
		return resetWSLRecovery(ctx, env, opts, out)
	}
	if opts.EnableAutostart {
		return enableAutostart(ctx, env, opts, out)
	}
	if opts.DisableAutostart {
		return disableAutostart(ctx, env, opts, out)
	}
	if opts.StopService {
		return stopService(ctx, env, opts, out)
	}
	if opts.StartService {
		return startService(ctx, env, opts, out)
	}
	if opts.RefreshDeviceID {
		if !opts.PreviewDeviceID && !opts.ConfirmRefresh {
			return errors.New("refresh-device-id requires --yes to confirm")
		}
		if err := cancellationErr(ctx, opts); err != nil {
			return err
		}
		return refreshDeviceID(ctx, env, opts, out)
	}
	if opts.Action == "install" {
		if err := requireLocalAssets(env, opts); err != nil {
			return err
		}
	}
	switch backend {
	case "native":
		if env.OS == "windows" {
			return installWindowsNative(ctx, env, opts, out)
		}
		return installLinux(ctx, env, opts, out)
	case "wsl":
		return installWSL(ctx, env, opts, out)
	default:
		return fmt.Errorf("unknown backend %q", backend)
	}
}

func normalizeOptions(env Env, opts Options) Options {
	if opts.Action == "" {
		opts.Action = "install"
	}
	if opts.Backend == "" {
		opts.Backend = "auto"
	}
	nativeWindows := env.OS == "windows" && EffectiveBackend(env, opts.Backend) == "native"
	if opts.BinDir == "" {
		opts.BinDir = executableDir()
	}
	if opts.Prefix == "" || (nativeWindows && opts.Prefix == "/usr/local") {
		if nativeWindows {
			opts.Prefix = defaultNativeWindowsPrefix()
		} else {
			opts.Prefix = "/usr/local"
		}
	}
	if opts.User == "" {
		if u := strings.TrimSpace(os.Getenv("SUDO_USER")); u != "" {
			opts.User = u
		} else {
			opts.User = currentUser()
		}
	}
	if nativeWindows {
		if opts.Home == "" {
			cfgPath := opts.ConfigPath
			if cfgPath == "" {
				cfgPath = defaultNativeWindowsConfigPath()
			}
			opts.Home = nativeWindowsServerHome(opts.Prefix, cfgPath)
		}
	} else if opts.Home == "" {
		opts.Home = homeForUser(opts.User)
	}
	if opts.Distro == "" {
		opts.Distro = "flashserver_ubuntu"
	} else if opts.Distro != "flashserver_ubuntu" && !opts.DistroExplicit {
		opts.DistroExplicit = true
	}
	if opts.Addr == "" {
		opts.Addr = "127.0.0.1:8790"
	}
	// Authentication is off by default: this is a single-user local daemon.
	// Pass --token to require X-Flashcli-Token/Bearer on every API call.
	if opts.ServiceName == "" {
		opts.ServiceName = "flashserver"
	}
	if opts.ConfigPath == "" {
		if nativeWindows {
			opts.ConfigPath = defaultNativeWindowsConfigPath()
		} else {
			opts.ConfigPath = "/etc/flashserver/config.json"
		}
	}
	if opts.AgentServiceName == "" {
		opts.AgentServiceName = "flashserver-agent"
	}
	if opts.AgentListen == "" {
		opts.AgentListen = "127.0.0.1:0"
	}
	if opts.AgentControlFile == "" {
		if env.OS == "windows" {
			opts.AgentControlFile = defaultWindowsAgentControlPath()
		} else {
			opts.AgentControlFile = "/run/flashcli/control.json"
		}
	}
	if opts.AgentControlFileMode == "" {
		// The control file carries a bearer token that can start, stop and
		// repair the runtime. Keep it group-readable instead of world-readable;
		// the package adds desktop users to the group.
		opts.AgentControlFileMode = "0640"
	}
	if opts.AgentControlFileGroup == "" && env.OS == "linux" && opts.AgentControlFileMode == "0640" {
		opts.AgentControlFileGroup = "flashcli"
	}
	if opts.MinCompatible == "" {
		opts.MinCompatible = version.MinCompatible
	}
	if opts.LockPath == "" {
		// On Windows opts.Home is a path inside WSL. Joining it here would
		// create a drive-root directory on the host and would not match the
		// Agent's lock under the Windows user home, so use the host state dir.
		if env.OS == "windows" {
			opts.LockPath = filepath.Join(paths.Home(), "runtime.lock")
		} else {
			opts.LockPath = filepath.Join(opts.Home, "runtime.lock")
		}
	}
	return opts
}

type installer struct {
	env               Env
	opts              Options
	out               io.Writer
	runner            commandRunner
	prepareLocation   func(string) error
	wait              func(context.Context, time.Duration) error
	identity          func() (string, string, error)
	wingetRun         func(context.Context, string, []string, string) childProcessResult
	processActivity   func(int, int64) (processActivityState, error)
	readMachineGuard  func() (wslInstallGuard, bool, error)
	writeMachineGuard func(wslInstallGuard) error
	writeDistroMarker func(string) error
	targetSID         string
	newDistro         bool
}

type processActivityState uint8

const (
	processActivityUnknown processActivityState = iota
	processActivityInactive
	processActivityActive
)

// wslInstallGuard is the small machine-wide part of WSL install history. It
// intentionally excludes per-user command output and log paths.
type wslInstallGuard struct {
	Version        int       `json:"version"`
	RunID          string    `json:"run_id"`
	TargetSID      string    `json:"target_sid"`
	Stage          string    `json:"stage"`
	UpdatedAt      time.Time `json:"updated_at"`
	PID            int       `json:"pid,omitempty"`
	ProcessCreated int64     `json:"process_created_filetime,omitempty"`
}

type childProcessResult struct {
	started        bool
	finished       bool
	exitCode       int
	exitErr        error
	pid            int
	startedAt      time.Time
	processCreated int64
}

// commandRunner captures a child process' output. Tests inject a fake runner
// so Windows setup paths never need to invoke WSL or DISM.
type commandRunner func(context.Context, string, ...string) ([]byte, error)

// geteuid is os.Geteuid behind a variable so tests can exercise the root-only
// install/service paths without running as root.
var geteuid = os.Geteuid

// mirrorEnvContent enables the domestic mirrors by default. The desktop's
// mirror toggle removes/rewrites this file later.
func mirrorEnvContent() []byte {
	return []byte("# Generated by FlashServer setup: domestic mirrors\n" +
		"FLASHCLI_USE_MIRROR=1\n" +
		"PIP_INDEX_URL=" + mirror.DefaultPipIndexURL + "\n" +
		"PIP_TRUSTED_HOST=" + mirror.DefaultPipTrustedHost + "\n" +
		"HF_ENDPOINT=" + mirror.DefaultHFEndpoint + "\n" +
		"FLASHCLI_PREFER_HF_MIRROR=1\n" +
		"FLASHCLI_GIT_PROXY=" + mirror.DefaultGitProxyPrefix + "\n" +
		"FLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git\n" +
		"GOPROXY=https://goproxy.cn,direct\n" +
		"GOSUMDB=sum.golang.google.cn\n")
}

// activeStep tracks the step currently running so the heartbeat can explain a
// long quiet period (for example while `wsl --install` waits on the Store).
var activeStep struct {
	mu    sync.Mutex
	name  string
	since time.Time
}

// startHeartbeat periodically writes a line to out while a step is active.
// The returned function stops the goroutine. Callers must serialize writes to
// out (the setup command uses a mutex-protected writer).
func startHeartbeat(out io.Writer, interval time.Duration) func() {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				activeStep.mu.Lock()
				name, since := activeStep.name, activeStep.since
				activeStep.mu.Unlock()
				if name == "" {
					continue
				}
				fmt.Fprintf(out, "  %s: still working (%ds)\n", name, int(time.Since(since).Seconds()))
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

// diag receives child-process output (wsl.exe, schtasks.exe). It defaults to
// discard so the user-facing output stays clean; main redirects it to a log.
var diag io.Writer = io.Discard

// SetLog redirects child-process diagnostics to w.
func SetLog(w io.Writer) {
	if w != nil {
		diag = w
	}
}

func (i installer) printf(format string, args ...any) {
	fmt.Fprintf(i.out, format, args...)
}

// emitPhase writes one machine-readable progress line. The control Agent and
// the UI installer read these instead of scraping human-friendly text.
func emitPhase(out io.Writer, phase string, percent int, msg string) {
	fmt.Fprintf(out, "PHASE %s %d %s\n", phase, percent, msg)
}

func (i installer) run(ctx context.Context, name string, args ...string) error {
	if i.opts.DryRun {
		i.printf("$ %s %s\n", name, strings.Join(args, " "))
		return nil
	}
	if i.runner != nil {
		output, err := i.runner(ctx, name, args...)
		if len(output) > 0 {
			_, _ = i.out.Write(redactDiagnostic(normalizeDiagnostic(output)))
		}
		return err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsole(cmd)
	cmd.Stdout = i.out
	cmd.Stderr = i.out
	return cmd.Run()
}

// runDiag is like run but sends child output to the diagnostic log instead of
// the progress stream. Windows tools (notably wsl.exe) emit UTF-16LE; decode
// it before writing so Inno can read setup.log as UTF-8 without mojibake.
func (i installer) runDiag(ctx context.Context, name string, args ...string) error {
	_, err := i.runDiagOutput(ctx, name, args...)
	return err
}

func (i installer) runDiagOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	return i.runDiagOutputMode(ctx, true, name, args...)
}

func (i installer) runDiagOutputQuiet(ctx context.Context, name string, args ...string) ([]byte, error) {
	return i.runDiagOutputMode(ctx, false, name, args...)
}

func (i installer) runDiagOutputMode(ctx context.Context, logOutput bool, name string, args ...string) ([]byte, error) {
	if i.opts.DryRun {
		i.printf("$ %s %s\n", name, strings.Join(args, " "))
		return nil, nil
	}
	var output []byte
	var err error
	if i.runner != nil {
		output, err = i.runner(ctx, name, args...)
	} else {
		cmd := exec.CommandContext(ctx, name, args...)
		hideConsole(cmd)
		output, err = cmd.CombinedOutput()
	}
	decoded := normalizeDiagnostic(output)
	if logOutput && len(decoded) > 0 {
		_, _ = diag.Write(redactDiagnostic(decoded))
	}
	return decoded, err
}

// runDiagOutputStreams captures stdout and stderr separately for read-only
// preflight queries that need precise failure diagnostics.
func (i installer) runDiagOutputStreams(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	if i.opts.DryRun {
		i.printf("$ %s %s\n", name, strings.Join(args, " "))
		return nil, nil, nil
	}
	if i.runner != nil {
		output, err := i.runner(ctx, name, args...)
		return normalizeDiagnostic(output), nil, err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsole(cmd)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return normalizeDiagnostic(stdout.Bytes()), normalizeDiagnostic(stderr.Bytes()), err
}

// normalizeDiagnostic converts UTF-16LE output to UTF-8; plain ASCII/UTF-8
// output is returned unchanged.
func normalizeDiagnostic(b []byte) []byte {
	hasNUL := false
	for _, c := range b {
		if c == 0 {
			hasNUL = true
			break
		}
	}
	if !hasNUL {
		return b
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		units = append(units, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return []byte(strings.ToValidUTF8(string(utf16.Decode(units)), "?"))
}

var diagnosticRedactors = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(https?://)[^/@\s]+:[^/@\s]+@`),
	regexp.MustCompile(`(?i)(authorization\s*:\s*(?:bearer|basic)\s+)[^\s]+`),
	regexp.MustCompile(`(?i)(\bbearer\s+)[^\s,;]+`),
	regexp.MustCompile(`(?i)((?:^|[?&\s])(?:access[_-]?token|api[_-]?key|x-api-key|client[_-]?secret|password|passwd|secret|token|sig|signature|si|sip|spr|st|se|sp|sv|sr|srt|ss|sdd|saoid|suoid|scid|skoid|sktid|skt|ske|sks|skv|x-amz-(?:signature|credential|security-token)|x-goog-(?:signature|credential))\s*[:=]\s*)[^&#\s,;"']+`),
}

// RedactDiagnostic is shared by setup diagnostics and the setup command log.
func RedactDiagnostic(b []byte) []byte {
	text := string(b)
	text = diagnosticRedactors[0].ReplaceAllString(text, `${1}[REDACTED]@`)
	text = diagnosticRedactors[1].ReplaceAllString(text, `${1}[REDACTED]`)
	text = diagnosticRedactors[2].ReplaceAllString(text, `${1}[REDACTED]`)
	text = diagnosticRedactors[3].ReplaceAllString(text, `${1}[REDACTED]`)
	return []byte(text)
}

func redactDiagnostic(b []byte) []byte { return RedactDiagnostic(b) }

func (i installer) pause(ctx context.Context, duration time.Duration) error {
	if i.wait != nil {
		return i.wait(ctx, duration)
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (i installer) writeFile(path string, data []byte, mode os.FileMode, desc string) error {
	i.printf("write %s (%s)\n", path, desc)
	if i.opts.DryRun {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
}

func (i installer) copyBinary(name, dest string) error {
	src := resolveBinary(i.opts.BinDir, name, i.env.OS, i.env.Arch)
	i.printf("install %s -> %s\n", src, dest)
	if i.opts.DryRun || filepath.Clean(src) == filepath.Clean(dest) {
		return nil
	}
	if err := copyFile(src, dest); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	return nil
}

// installSetupBinary copies the running setup executable into the install
// prefix so the Agent can find a sibling flashserver-setup later.
func (i installer) installSetupBinary(dest string) error {
	// Prefer the payload's setup binary; otherwise install the running setup
	// executable.
	src := resolveBinary(i.opts.BinDir, "flashserver-setup", i.env.OS, i.env.Arch)
	if !fileExists(src) {
		exe, err := os.Executable()
		if err != nil {
			i.printf("warn: cannot resolve setup executable: %v\n", err)
			return nil
		}
		src = exe
	}
	i.printf("install %s -> %s\n", src, dest)
	if i.opts.DryRun || filepath.Clean(src) == filepath.Clean(dest) {
		return nil
	}
	if err := copyFile(src, dest); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	return nil
}

func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	// Write a sibling temp file and rename it into place: replacing a running
	// executable in place fails with ETXTBSY, an atomic rename does not.
	tmp := dest + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func resolveBinary(dir, name, goos, goarch string) string {
	candidates := []string{
		filepath.Join(dir, name),
		filepath.Join(dir, name+"-"+goos+"-"+goarch),
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return candidates[0]
}

// sysExe resolves a Windows system utility by absolute path. Go's exec refuses
// PATH hits that resolve relative to the current directory, and elevated
// processes are often started in C:\Windows\System32. On other platforms the
// name is returned unchanged.
func sysExe(name string) string {
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return name
}

func currentUser() string {
	if u := strings.TrimSpace(os.Getenv("USER")); u != "" {
		return u
	}
	if u := strings.TrimSpace(os.Getenv("USERNAME")); u != "" {
		return u
	}
	return "root"
}

func userHome() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return "."
	}
	return h
}

func homeForUser(name string) string {
	if name == "" {
		return filepath.Join(userHome(), ".flashcli")
	}
	if u, err := user.Lookup(name); err == nil && u.HomeDir != "" {
		return filepath.Join(u.HomeDir, ".flashcli")
	}
	return filepath.Join(userHome(), ".flashcli")
}

func executableDirOf(exe string) string {
	return filepath.Dir(exe)
}
