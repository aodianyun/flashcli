//go:build windows

package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/aodianyun/flashcli/go/internal/mirror"
)

func nativeAgentTaskName(opts Options) string {
	if name := strings.TrimSpace(opts.AgentServiceName); name != "" {
		return name
	}
	return "flashserver-agent"
}

const nativeAgentRunKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

// registerNativeAgentAutostart writes a per-user HKCU Run entry. A current-user
// ONLOGON scheduled task requires administrator rights, which contradicts the
// no-admin native installer; the Run entry launches the hidden wscript wrapper
// at interactive logon for this user and is removed on uninstall or when
// autostart is disabled by the user.
func registerNativeAgentAutostart(ctx context.Context, opts Options, vbs string) error {
	value := `"` + sysExe("wscript.exe") + `" //B "` + vbs + `"`
	cmd := exec.CommandContext(ctx, sysExe("reg.exe"),
		"add", nativeAgentRunKey, "/v", nativeAgentTaskName(opts), "/t", "REG_SZ", "/d", value, "/f")
	cmd.Stdout = diag
	cmd.Stderr = diag
	return cmd.Run()
}

func unregisterNativeAgentAutostart(ctx context.Context, opts Options) {
	_ = exec.CommandContext(ctx, sysExe("reg.exe"),
		"delete", nativeAgentRunKey, "/v", nativeAgentTaskName(opts), "/f").Run()
}

func startNativeAgentWrapper(ctx context.Context, vbs string) error {
	if _, err := os.Stat(vbs); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, sysExe("wscript.exe"), "//B", vbs)
	hideConsole(cmd)
	return cmd.Start()
}

func resolveNativeWindowsBinary(binDir, base, arch string) string {
	candidates := []string{
		filepath.Join(binDir, base+"-windows-"+arch+".exe"),
		filepath.Join(binDir, base+".exe"),
		filepath.Join(binDir, base),
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return candidates[0]
}

func nativeProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	kernel := syscall.NewLazyDLL("kernel32.dll")
	open := kernel.NewProc("OpenProcess")
	getExit := kernel.NewProc("GetExitCodeProcess")
	closeHandle := kernel.NewProc("CloseHandle")
	lastErr := kernel.NewProc("GetLastError")
	h, _, _ := open.Call(0x1000, 0, uintptr(pid))
	if h == 0 {
		if errno, _, _ := lastErr.Call(); errno == 5 {
			return true
		}
		return false
	}
	defer closeHandle.Call(h)
	var code uint32
	ok, _, _ := getExit.Call(h, uintptr(unsafe.Pointer(&code)))
	return ok != 0 && code == 259
}

func killNativePID(pid int) {
	if pid <= 0 {
		return
	}
	cmd := exec.CommandContext(context.Background(), sysExe("taskkill.exe"), "/PID", fmt.Sprint(pid), "/T", "/F")
	hideConsole(cmd)
	_ = cmd.Run()
}

func stopNativeDaemonFromState(stateDir string) {
	pidFile := filepath.Join(stateDir, "flashserver.pid")
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	var pid int
	if _, serr := fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid); serr != nil || pid <= 0 {
		_ = os.Remove(pidFile)
		return
	}
	killNativePID(pid)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && nativeProcessAlive(pid) {
		time.Sleep(100 * time.Millisecond)
	}
	_ = os.Remove(pidFile)
}

func readNativeAgentEndpoint(stateDir string) (string, string) {
	data, err := os.ReadFile(filepath.Join(stateDir, "control.json"))
	if err != nil {
		return "", ""
	}
	var endpoint struct {
		ControlURL string `json:"control_url"`
		Token      string `json:"token"`
	}
	if json.Unmarshal(data, &endpoint) != nil {
		return "", ""
	}
	return strings.TrimRight(endpoint.ControlURL, "/"), endpoint.Token
}

func nativeAgentCall(ctx context.Context, stateDir, method, path string) error {
	base, token := readNativeAgentEndpoint(stateDir)
	if base == "" || token == "" {
		return fmt.Errorf("agent control endpoint is unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 35 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("agent %s %s returned HTTP %d", method, path, resp.StatusCode)
	}
	return nil
}

func nativeStateAgentDir(opts Options) string {
	dir := WindowsStatePath("agent")
	if dir == "" {
		dir = filepath.Join(opts.Home, "agent")
	}
	return dir
}

func nativeAutostartPath(opts Options) string {
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		home = defaultNativeWindowsHome()
	}
	return filepath.Join(home, "flashserver", "autostart")
}

func writeNativeAutostartMarker(opts Options, enabled bool) error {
	path := nativeAutostartPath(opts)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	value := "disabled\n"
	if enabled {
		value = "enabled\n"
	}
	return os.WriteFile(path, []byte(value), 0o644)
}

func killWindowsProcessesWithCommandLine(ctx context.Context, name, needle string) {
	if strings.TrimSpace(needle) == "" {
		return
	}
	psQuote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	filter := "Name='powershell.exe' OR Name='wscript.exe'"
	if name != "" {
		filter = "Name='" + strings.ReplaceAll(name, "'", "''") + "'"
	}
	script := "$ErrorActionPreference='SilentlyContinue'; " +
		"$needle=" + psQuote(needle) + "; " +
		"Get-CimInstance Win32_Process -Filter \"" + filter + "\" | " +
		"Where-Object { $_.CommandLine -and $_.CommandLine.IndexOf($needle, [StringComparison]::OrdinalIgnoreCase) -ge 0 } | " +
		"ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }"
	cmd := exec.CommandContext(ctx, sysExe("powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
	hideConsole(cmd)
	_ = cmd.Run()
}

// stopNativeAgentAt stops only the Agent wrapper and daemon recorded under
// stateDir. It must never kill unrelated flashserver-agent.exe processes (for
// example a WSL-flavored or test instance).
func stopNativeAgentAt(ctx context.Context, stateDir, _ string) {
	killWindowsProcessesWithCommandLine(ctx, "", filepath.Join(stateDir, "flashserver-agent.ps1"))
	if pid := readControlPID(filepath.Join(stateDir, "control.json")); pid > 0 {
		killNativePID(pid)
	}
	stopNativeDaemonFromState(stateDir)
	time.Sleep(300 * time.Millisecond)
}

func installWindowsNativeAgent(ctx context.Context, opts Options, i *installer) error {
	stateRoot := WindowsStateDir()
	if stateRoot == "" {
		return fmt.Errorf("LOCALAPPDATA is not set")
	}
	dir := nativeStateAgentDir(opts)
	if !opts.DryRun {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	arch := i.env.Arch
	src := resolveNativeWindowsBinary(opts.BinDir, "flashserver-agent", arch)
	dest := filepath.Join(dir, "flashserver-agent.exe")
	if !fileExists(src) {
		return fmt.Errorf("missing Windows agent binary: %s", src)
	}
	i.printf("install agent %s -> %s\n", src, dest)
	if !opts.DryRun {
		stopNativeAgentAt(ctx, dir, nativeAgentTaskName(opts))
		if err := copyWindowsFile(src, dest); err != nil {
			return err
		}
	}
	control := filepath.Join(dir, "control.json")
	ps1 := filepath.Join(dir, "flashserver-agent.ps1")
	vbs := filepath.Join(dir, "flashserver-agent.vbs")
	setupExe, _ := os.Executable()
	flashserverBin := filepath.Join(opts.Prefix, "flashserver.exe")
	if !opts.DryRun {
		args := []string{
			"--listen", "127.0.0.1:0",
			"--control-file", control,
			"--service", opts.ServiceName,
			"--backend", "native",
			"--flashserver-bin", flashserverBin,
			"--state-dir", dir,
			"--api-url", agentAPIURL(opts),
			"--home", opts.Home,
			"--config", opts.ConfigPath,
			"--addr", opts.Addr,
			"--lock-file", opts.LockPath,
			"--setup-bin", setupExe,
			"--install-bin-dir", opts.BinDir,
			"--prefix", opts.Prefix,
			"--min-compatible", opts.MinCompatible,
		}
		if strings.TrimSpace(opts.User) != "" {
			args = append(args, "--user", opts.User)
		}
		script := windowsAgentWatchdogScript(dest, control, args)
		if err := os.WriteFile(ps1, append([]byte{0xEF, 0xBB, 0xBF}, []byte(script)...), 0o755); err != nil {
			return err
		}
		vbsText := "Set sh = CreateObject(\"WScript.Shell\")\r\n" +
			"Do\r\n" +
			"  sh.Run \"powershell.exe -NoProfile -ExecutionPolicy Bypass -File \"\"" +
			strings.ReplaceAll(ps1, `"`, `""`) + "\"\"\", 0, True\r\n" +
			"  WScript.Sleep 3000\r\n" +
			"Loop\r\n"
		if err := writeUTF16LE(vbs, vbsText); err != nil {
			return err
		}
	}
	i.printf("register current-user logon entry %s: %s\n", nativeAgentTaskName(opts), vbs)
	if opts.DryRun {
		return nil
	}
	if err := registerNativeAgentAutostart(ctx, opts, vbs); err != nil {
		return fmt.Errorf("register current-user logon entry: %w", err)
	}
	if err := startNativeAgentWrapper(ctx, vbs); err != nil {
		i.printf("warn: could not start agent logon wrapper: %v\n", err)
	}
	return nil
}

func installWindowsNative(ctx context.Context, env Env, opts Options, out io.Writer) error {
	i := installer{env: env, opts: opts, out: out}
	stateDir := WindowsStateDir()
	if stateDir == "" {
		return fmt.Errorf("LOCALAPPDATA is not set")
	}
	stateAgent := nativeStateAgentDir(opts)
	emitPhase(out, "installing", 10, "installing Windows binaries")
	if !opts.DryRun {
		if err := os.MkdirAll(opts.Prefix, 0o755); err != nil {
			return fmt.Errorf("create install directory %s: %w", opts.Prefix, err)
		}
		if err := os.MkdirAll(opts.Home, 0o755); err != nil {
			return fmt.Errorf("create FLASHCLI_HOME %s: %w", opts.Home, err)
		}
	}

	// Stop the existing daemon (and Agent when replacing it) before overwriting
	// binaries that Windows keeps locked while running.
	if !opts.DryRun {
		if opts.Agent {
			stopNativeAgentAt(ctx, stateAgent, nativeAgentTaskName(opts))
		} else {
			stopNativeDaemonFromState(stateAgent)
		}
	}

	arch := env.Arch
	for _, spec := range []struct {
		base string
		dest string
	}{
		{"flashcli", filepath.Join(opts.Prefix, "flashcli.exe")},
		{"flashserver", filepath.Join(opts.Prefix, "flashserver.exe")},
	} {
		src := resolveNativeWindowsBinary(opts.BinDir, spec.base, arch)
		if !fileExists(src) {
			return fmt.Errorf("missing Windows binary in payload: %s", src)
		}
		i.printf("install %s -> %s\n", src, spec.dest)
		if !opts.DryRun && filepath.Clean(src) != filepath.Clean(spec.dest) {
			if err := copyWindowsFile(src, spec.dest); err != nil {
				return fmt.Errorf("install %s: %w", spec.base, err)
			}
		}
	}

	// Bundle the protocol wheel where the Windows CLI discovers it
	// (FLASHCLI_HOME/lib).
	if wheel := bundleWheel(opts.BinDir); wheel != "" {
		if err := validateWheel(wheel); err != nil {
			return err
		}
		libDir := filepath.Join(opts.Home, "lib")
		target := filepath.Join(libDir, filepath.Base(wheel))
		i.printf("install bundle wheel %s -> %s\n", wheel, target)
		if !opts.DryRun {
			if err := os.MkdirAll(libDir, 0o755); err != nil {
				return err
			}
			if filepath.Clean(wheel) != filepath.Clean(target) {
				if err := copyWindowsFile(wheel, target); err != nil {
					return err
				}
			}
		}
	} else {
		i.printf("warn: flashcli_bundle-*.whl not found in %s; bundle venvs may fall back to git\n", opts.BinDir)
	}

	emitPhase(out, "installing", 40, "writing configuration")
	cfgPath := opts.ConfigPath
	requested := opts.Addr
	if data, err := os.ReadFile(cfgPath); err == nil {
		var prev struct {
			Addr string `json:"addr"`
		}
		if json.Unmarshal(data, &prev) == nil {
			if addr := strings.TrimSpace(prev.Addr); addr != "" && (opts.Addr == "" || opts.Addr == "127.0.0.1:8790") {
				requested = addr
			}
		}
	}
	if !opts.DryRun {
		addr, err := selectAddr(requested)
		if err != nil {
			return err
		}
		if addr != requested {
			i.printf("API address %s is unavailable; using %s\n", requested, addr)
		}
		opts.Addr = addr
		cfg, err := json.MarshalIndent(map[string]any{
			"addr":         opts.Addr,
			"token":        opts.Token,
			"flashcli_bin": filepath.Join(opts.Prefix, "flashcli.exe"),
			"public_host":  "127.0.0.1",
			"serve_host":   "127.0.0.1",
			"log_dir":      filepath.Join(opts.Home, "logs", "serve"),
			"max_loaded":   0,
		}, "", "  ")
		if err != nil {
			return err
		}
		if err := i.writeFile(cfgPath, append(cfg, '\n'), 0o600, "flashserver config"); err != nil {
			return err
		}
		if err := writeClientAPI(opts.Addr); err != nil {
			return err
		}
		if err := i.writeFile(filepath.Join(opts.Home, mirror.EnvFile), mirrorEnvContent(), 0o644, "domestic mirrors"); err != nil {
			return err
		}
	}
	if opts.NoService {
		i.printf("service install skipped; start manually:\n")
		i.printf("  FLASHCLI_HOME=%s %s --config %s\n", opts.Home, filepath.Join(opts.Prefix, "flashserver.exe"), cfgPath)
		return nil
	}

	emitPhase(out, "starting", 70, "installing the control agent")
	// Native Windows runs the shared daemon under the per-user control agent;
	// the service path always installs it even if the caller omitted --agent.
	opts.Agent = true
	if err := installWindowsNativeAgent(ctx, opts, &i); err != nil {
		return err
	}
	if !opts.DryRun {
		marker := nativeAutostartPath(opts)
		if _, err := os.Stat(marker); os.IsNotExist(err) {
			if err := writeNativeAutostartMarker(opts, true); err != nil {
				return err
			}
		}
	}
	if opts.DryRun {
		return nil
	}
	emitPhase(out, "checking_health", 95, "waiting for /health")
	if err := waitHealth(ctx, opts.Addr, opts.Token); err != nil {
		return fmt.Errorf("%w\nAgent/daemon logs: %s", err, filepath.Join(stateAgent, "logs", "flashserver.log"))
	}
	i.printf("\nFlashServer is running: %s/health\n", clientAPIURL())
	i.printf("Config: %s\n", cfgPath)
	return nil
}

func uninstallWindowsNative(ctx context.Context, env Env, opts Options, out io.Writer) error {
	i := installer{env: env, opts: opts, out: out}
	stateDir := WindowsStateDir()
	stateAgent := nativeStateAgentDir(opts)

	i.printf("remove current-user logon entry %s\n", nativeAgentTaskName(opts))
	unregisterNativeAgentAutostart(ctx, opts)
	stopNativeAgentAt(ctx, stateAgent, nativeAgentTaskName(opts))
	time.Sleep(200 * time.Millisecond)

	_ = os.Remove(filepath.Join(stateDir, "config.json"))
	_ = os.Remove(filepath.Join(stateDir, "api-url.txt"))
	_ = os.Remove(nativeAutostartPath(opts))
	_ = os.RemoveAll(stateAgent)
	for _, name := range []string{"flashserver.exe", "flashserver-agent.exe"} {
		if err := os.Remove(filepath.Join(opts.Prefix, name)); err != nil && !os.IsNotExist(err) {
			i.printf("warn: remove %s: %v\n", name, err)
		}
	}
	if opts.RemoveCLI {
		_ = os.Remove(filepath.Join(opts.Prefix, "flashcli.exe"))
	}
	if opts.PurgeModels {
		if safeNativeDataPath(opts.Home) {
			i.printf("remove model caches %s\n", opts.Home)
			if err := os.RemoveAll(opts.Home); err != nil {
				i.printf("warn: remove %s: %v\n", opts.Home, err)
			}
		} else {
			i.printf("warn: refusing to purge unsafe path %q\n", opts.Home)
		}
	}
	if opts.PurgeSettings {
		purgeNativeClientSettings(&i, stateDir)
	}
	kept := "kept model caches and settings"
	if opts.PurgeModels && opts.PurgeSettings {
		kept = "removed model caches and settings"
	} else if opts.PurgeModels {
		kept = "removed model caches, kept settings"
	} else if opts.PurgeSettings {
		kept = "kept model caches, removed settings"
	}
	i.printf("removed native Windows flashserver binaries/config/agent; %s\n", kept)
	return nil
}

func purgeNativeClientSettings(i *installer, stateDir string) {
	// Remove user settings but preserve logs/diagnostics. The setup log is
	// normally still open in this process, and logs help diagnose uninstalls.
	for _, name := range []string{"settings.json", "api-url.txt", "config.json", "distro.txt", "ui-state.json"} {
		if err := os.Remove(filepath.Join(stateDir, name)); err != nil && !os.IsNotExist(err) {
			i.printf("warn: remove client state %s: %v\n", name, err)
		}
	}
	for _, dir := range []string{"agent", "setup"} {
		if err := os.RemoveAll(filepath.Join(stateDir, dir)); err != nil {
			i.printf("warn: remove client state %s: %v\n", dir, err)
		}
	}
	i.printf("client settings under %s were removed; logs were preserved\n", stateDir)
}

func readControlPID(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var payload struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return 0
	}
	return payload.PID
}

func safeNativeDataPath(path string) bool {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." || clean == string(filepath.Separator) {
		return false
	}
	if vol := filepath.VolumeName(clean); vol == "" || clean == vol+string(filepath.Separator) {
		return false
	}
	if strings.EqualFold(clean, filepath.Clean(userHome())) {
		return false
	}
	return true
}

func stopNativeService(ctx context.Context, opts Options, out io.Writer) error {
	stateAgent := nativeStateAgentDir(opts)
	if err := nativeAgentCall(ctx, stateAgent, http.MethodPost, "/v1/runtime/stop"); err != nil {
		stopNativeDaemonFromState(stateAgent)
	}
	if err := writeNativeAutostartMarker(opts, false); err != nil {
		return err
	}
	stopNativeDaemonFromState(stateAgent)
	fmt.Fprintln(out, "FlashServer stopped and auto-start disabled.")
	fmt.Fprintln(out, "Start it again with `flashserver-setup --backend native --start-service`.")
	return nil
}

func enableNativeAutostart(ctx context.Context, opts Options, out io.Writer) error {
	if err := writeNativeAutostartMarker(opts, true); err != nil {
		return err
	}
	fmt.Fprintln(out, "Auto-start enabled; FlashServer is not started.")
	return nil
}

func disableNativeAutostart(ctx context.Context, opts Options, out io.Writer) error {
	if err := writeNativeAutostartMarker(opts, false); err != nil {
		return err
	}
	fmt.Fprintln(out, "Auto-start disabled; FlashServer is still running.")
	return nil
}

func startNativeService(ctx context.Context, opts Options, out io.Writer) error {
	stateAgent := nativeStateAgentDir(opts)
	if err := writeNativeAutostartMarker(opts, true); err != nil {
		return err
	}
	if err := nativeAgentCall(ctx, stateAgent, http.MethodPost, "/v1/runtime/start"); err != nil {
		pid := readControlPID(filepath.Join(stateAgent, "control.json"))
		if pid > 0 && nativeProcessAlive(pid) {
			return fmt.Errorf("start via Agent: %w", err)
		}
		vbs := filepath.Join(stateAgent, "flashserver-agent.vbs")
		if rerr := startNativeAgentWrapper(ctx, vbs); rerr != nil {
			return fmt.Errorf("start Agent logon wrapper: %v (agent API: %v)", rerr, err)
		}
	}
	if err := waitHealth(ctx, opts.Addr, opts.Token); err != nil {
		return err
	}
	fmt.Fprintln(out, "FlashServer started and auto-start enabled.")
	fmt.Fprintln(out, "Console: "+clientAPIURL()+"/")
	return nil
}
