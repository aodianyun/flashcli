package setup

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/aodianyun/flashcli/go/internal/autostart"
	"github.com/aodianyun/flashcli/go/internal/device"
	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/version"
)

// resolveDistro keeps existing Ubuntu installs working while new installs use
// a dedicated flashserver_ubuntu distro. WSL has no in-place rename.
func resolveDistro(_ context.Context, _ Env, opts Options) Options {
	if opts.DistroExplicit {
		return opts
	}
	if marked := readDistroMarker(); marked != "" {
		opts.Distro = marked
	} else if legacy := legacyDistroFromKeepalive(); legacy != "" {
		// Older FlashServer releases recorded their WSL target only in the
		// generated keepalive script. Reading it does not start the distro.
		opts.Distro = legacy
	} else {
		opts.Distro = "flashserver_ubuntu"
	}
	return opts
}

func writeDistroMarker(name string) error {
	if err := checkDistroMarker(name); err != nil {
		return err
	}
	if strings.EqualFold(readDistroMarker(), name) {
		return nil
	}
	dir := WindowsStateDir()
	path := filepath.Join(dir, "distro.txt")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create FlashServer state directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".distro-*.tmp")
	if err != nil {
		return fmt.Errorf("create FlashServer distribution ownership marker: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("restrict FlashServer distribution ownership marker: %w", err)
	}
	if _, err := io.WriteString(tmp, name+"\n"); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write FlashServer distribution ownership marker: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("flush FlashServer distribution ownership marker: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close FlashServer distribution ownership marker: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		if strings.EqualFold(readDistroMarker(), name) {
			return nil
		}
		return fmt.Errorf("commit FlashServer distribution ownership marker: %w", err)
	}
	return nil
}

func checkDistroMarker(name string) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") {
		return errors.New("invalid WSL distribution name for the FlashServer ownership marker")
	}
	path := WindowsStatePath("distro.txt")
	if path == "" {
		return errors.New("LOCALAPPDATA is not set; cannot verify FlashServer distribution ownership")
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("FlashServer distribution ownership marker is not a regular file")
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read FlashServer distribution ownership marker: %w", readErr)
		}
		marked := strings.TrimSpace(string(data))
		if marked == "" || strings.ContainsAny(marked, "\x00\r\n") {
			return errors.New("FlashServer distribution ownership marker is invalid")
		}
		if !strings.EqualFold(marked, name) {
			return fmt.Errorf("FlashServer already records distribution %q; refusing to replace its ownership marker with %q", marked, name)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect FlashServer distribution ownership marker: %w", err)
	}
	return nil
}

func readDistroMarker() string {
	path := WindowsStatePath("distro.txt")
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(data))
	if name == "" || strings.ContainsAny(name, "\x00\r\n") {
		return ""
	}
	return name
}

func distroMarkerOwns(name string) bool {
	if strings.EqualFold(readDistroMarker(), name) {
		return true
	}
	return strings.EqualFold(legacyDistroFromKeepalive(), name)
}

func legacyDistroFromKeepalive() string {
	path := WindowsStatePath("wsl-keepalive.vbs")
	if path == "" {
		return ""
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<10 {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	const prefix = "Set sh = CreateObject(\"WScript.Shell\")\nsh.Run \"wsl.exe -d "
	const service = " -u root systemctl start flashserver\", 0, True\nsh.Run \"wsl.exe -d "
	const suffix = " -u root -e sleep infinity\", 0, False\n"
	if !strings.HasPrefix(text, prefix) || !strings.HasSuffix(text, suffix) {
		return ""
	}
	middle := strings.TrimSuffix(strings.TrimPrefix(text, prefix), suffix)
	first, second, ok := strings.Cut(middle, service)
	if !ok || first == "" || !strings.EqualFold(first, second) {
		return ""
	}
	for _, r := range first {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return ""
		}
	}
	return first
}

// queryWSLDistroRegistered reads the registration list without starting a distro.
func queryWSLDistroRegistered(ctx context.Context, i *installer, name string) (bool, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := i.runDiagOutput(queryCtx, sysExe("wsl.exe"), "--list", "--quiet")
	if err != nil {
		return false, &wslDistroListError{cause: err, output: output}
	}
	for _, line := range strings.Split(string(normalizeDiagnostic(output)), "\n") {
		entry := strings.TrimLeft(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*")), "\ufeff")
		if strings.EqualFold(entry, name) {
			return true, nil
		}
	}
	return false, nil
}

type wslDistroListError struct {
	cause  error
	output []byte
}

func (e *wslDistroListError) Error() string { return e.cause.Error() }
func (e *wslDistroListError) Unwrap() error { return e.cause }

// Only recognizable absent-WSL/no-distro failures can use the clean-host
// registry fallback. A generic exit, timeout, or access error stays unknown.
func knownEmptyWSLListFailure(err error) bool {
	var listErr *wslDistroListError
	if !errors.As(err, &listErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	var exitErr interface{ ExitCode() int }
	if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
		return false
	}
	output := strings.ToLower(string(listErr.output))
	for _, phrase := range []string{
		"no installed distributions",
		"there are no installed distributions",
		"no distributions are installed",
		"windows subsystem for linux has not been enabled",
		"the wsl optional component is not enabled",
		"wsl optional component is not enabled",
		"windows subsystem for linux optional component is not enabled",
		"requires the windows subsystem for linux optional component",
		"optional component is not enabled",
		"0x8007007e",
		"0x8007019e",
		"没有已安装的分发版",
		"未安装任何分发版",
		"未启用适用于 linux 的 windows 子系统可选组件",
		"wsl 可选组件未启用",
		"可选组件未启用",
	} {
		if strings.Contains(output, phrase) {
			return true
		}
	}
	return false
}

var errWSLGuestProbe = errors.New("FlashServer WSL2 Guest probe failed")

func verifyOwnedWSLGuest(ctx context.Context, opts Options, i *installer) error {
	if !distroMarkerOwns(opts.Distro) {
		return fmt.Errorf("%w: WSL distribution %q is not confirmed as FlashServer-owned; no Guest command was run", ErrWSLUnknown, opts.Distro)
	}
	migrateMarker := !strings.EqualFold(readDistroMarker(), opts.Distro)
	version, err := queryWSLDistroVersion(ctx, opts.Distro, i)
	if err != nil {
		return fmt.Errorf("%w: could not verify WSL version for FlashServer distribution %q: %v", ErrWSLUnknown, opts.Distro, err)
	}
	if version != 2 {
		return fmt.Errorf("%w: FlashServer distribution %q is WSL %d; Setup will not convert it", ErrWSLUnsupported, opts.Distro, version)
	}
	i.printf("Verifying WSL2 Guest for the FlashServer-owned distribution %s\n", opts.Distro)
	if err := wslRootWithInstaller(ctx, opts, i, "true"); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w: distribution %q is WSL2 but its Guest probe failed: %w; the distribution was left unchanged", ErrWSLUnknown, errWSLGuestProbe, opts.Distro, err)
	}
	// Migrate the legacy keepalive-only ownership proof only after the Guest has
	// passed the version and root probes; a failed probe must not leave a marker.
	if migrateMarker {
		if err := i.writeDistroOwnershipMarker(opts.Distro); err != nil {
			return fmt.Errorf("%w: the legacy FlashServer distribution %q was identified, but its ownership marker could not be migrated: %v", ErrWSLUnknown, opts.Distro, err)
		}
	}
	return nil
}

func queryWSLDistroVersion(ctx context.Context, name string, i *installer) (int, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := i.runDiagOutput(queryCtx, sysExe("wsl.exe"), "--list", "--verbose")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(normalizeDiagnostic(output)), "\n") {
		entry := strings.TrimLeft(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*")), "\ufeff")
		if !strings.HasPrefix(strings.ToLower(entry), strings.ToLower(name)) {
			continue
		}
		if len(entry) > len(name) && !strings.ContainsRune(" \t", rune(entry[len(name)])) {
			continue
		}
		tail := strings.TrimSpace(entry[len(name):])
		fields := strings.Fields(tail)
		if len(fields) < 2 {
			continue
		}
		version, parseErr := strconv.Atoi(fields[len(fields)-1])
		if parseErr == nil && (version == 1 || version == 2) {
			return version, nil
		}
	}
	return 0, fmt.Errorf("WSL --list --verbose did not report distribution %q with version 1 or 2", name)
}

func ensureModelFirewall(ctx context.Context, i *installer) {
	rule := "FlashServer models"
	_ = exec.CommandContext(ctx, sysExe("netsh.exe"),
		"advfirewall", "firewall", "delete", "rule", "name="+rule).Run()
	cmd := exec.CommandContext(ctx, sysExe("netsh.exe"),
		"advfirewall", "firewall", "add", "rule", "name="+rule,
		"dir=in", "action=allow", "protocol=TCP", "localport=Any",
		"profile=private,domain")
	if err := cmd.Run(); err != nil {
		i.printf("warn: add Windows firewall rule: %v\n", err)
	}
}

func installWSL(ctx context.Context, env Env, opts Options, out io.Writer) error {
	i := installer{env: env, opts: opts, out: out}
	targetSID, err := validateWSLTargetIdentity(&i)
	if err != nil {
		return err
	}
	i.targetSID = targetSID
	linuxArch := env.Arch
	// WSL follows the Linux flashserver package layout: /usr/bin programs and,
	// for fresh installs, /var/lib/flashserver/.flashcli data. Existing WSL
	// installs keep the home recorded by their previous config (historically
	// /root/.flashcli) so cached model data is reused without migration.
	if strings.TrimSpace(opts.Prefix) == "" || opts.Prefix == "/usr/local" {
		opts.Prefix = "/usr"
	}
	opts.User = "root"
	binDir := path.Join(opts.Prefix, "bin")
	total := 9
	if err := prepareWSLGuestForInstall(ctx, opts, &i, out, total); err != nil {
		return err
	}
	// Resolve the data home only after the guest passed ownership verification
	// and is ready to execute commands. Existing installs keep their previous
	// home (read from the config) so caches are not orphaned.
	if strings.ContainsAny(opts.Home, `:\`) {
		opts.Home = ""
	}
	if strings.TrimSpace(opts.Home) == "" {
		opts.Home = readWSLServerHome(ctx, opts)
		if !safeWSLDataPath(opts.Home) {
			opts.Home = ""
		}
		if opts.Home == "" {
			opts.Home = defaultWSLServerHome
		}
	}
	if err := cancellationErr(ctx, opts); err != nil {
		return err
	}
	if err := stepf(out, 3, total, "Enabling systemd", func() error { return ensureSystemd(ctx, opts, &i) }); err != nil {
		return err
	}
	// systemd's default PATH omits the WSL2 driver mount, which hides nvidia-smi
	// from the service and from bundle subprocesses.
	opts.PathEnv = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/usr/lib/wsl/lib"
	if !opts.DryRun {
		addr, err := selectAddr(opts.Addr)
		if err != nil {
			return err
		}
		if addr != opts.Addr {
			i.printf("API address %s is unavailable; using %s\n", opts.Addr, addr)
		}
		opts.Addr = addr
		if err := writeClientAPI(addr); err != nil {
			return fmt.Errorf("write client API URL: %w", err)
		}
	}
	if err := stepf(out, 4, total, "Installing flashserver", func() error {
		if err := copyToWSL(ctx, opts, resolveBinary(opts.BinDir, "flashserver", "linux", linuxArch), path.Join(binDir, "flashserver")); err != nil {
			return err
		}
		// The old WSL layout exposed a bundled flashcli under /usr/local/bin.
		// The new install uses /usr/bin/flashserver modelserve and needs no
		// CLI binary; remove the obsolete files after installing the runtime.
		if err := wslRoot(ctx, opts, "rm", "-f", "/usr/local/bin/flashcli", "/usr/local/bin/flashserver"); err != nil {
			i.printf("warn: clean legacy WSL binaries: %v\n", err)
		}
		return installBundleSource(ctx, opts, &i)
	}); err != nil {
		return err
	}
	if err := stepf(out, 5, total, "Configuring Intel GPU runtime", func() error {
		return ensureWSLIntelRuntime(ctx, opts, &i)
	}); err != nil {
		return err
	}
	licenseCode := resolveLicenseCode(opts.LicenseCode, readWSLConfigLicenseCode(ctx, opts))
	config := map[string]any{
		"addr":        exposedAddr(opts.Addr),
		"token":       opts.Token,
		"public_host": "localhost",
		"serve_host":  "0.0.0.0",
		"log_dir":     path.Join(opts.Home, "logs", "serve"),
		"max_loaded":  0,
	}
	setLicenseCode(config, licenseCode)
	cfg, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if err := stepf(out, 6, total, "Writing configuration", func() error {
		if err := writeToWSL(ctx, opts, opts.ConfigPath, append(cfg, '\n'), 0o600); err != nil {
			return err
		}
		if err := writeToWSL(ctx, opts, path.Join(opts.Home, mirror.EnvFile), mirrorEnvContent(), 0o644); err != nil {
			return err
		}
		oldUnitID := ""
		if !opts.DryRun {
			oldUnitID = readWSLUnitDeviceID(ctx, opts)
		}
		preferredID := opts.DeviceID
		if preferredID == "" {
			preferredID = oldUnitID
		}
		preferredSource := device.OriginMigratedUnitEnv
		identity, err := ensureWindowsDeviceIdentity(ctx, linuxArch, preferredID, preferredSource)
		if err != nil {
			return fmt.Errorf("initialize device identity: %w", err)
		}
		opts.DeviceID = identity.DeviceID
		if opts.HardwareVendor == "" && opts.HardwareModel == "" && opts.HardwareSerial == "" {
			hardware := device.HardwareInfo(ctx)
			opts.HardwareVendor = hardware.Vendor
			opts.HardwareModel = hardware.Model
			opts.HardwareSerial = hardware.Serial
		}
		unit := systemdUnit(opts, binDir)
		if err := writeToWSL(ctx, opts, "/etc/systemd/system/"+opts.ServiceName+".service", []byte(unit), 0o644); err != nil {
			return err
		}
		return wslRoot(ctx, opts, "systemctl", "daemon-reload")
	}); err != nil {
		return err
	}
	if !opts.DryRun {
		if err := writeWindowsInstalledFlavor("wsl"); err != nil {
			return fmt.Errorf("record installed Windows flavor: %w", err)
		}
	}
	if opts.NoService {
		// Host-embed installers may want the WSL payload without a resident
		// service, autostart task, or control agent.
		i.printf("service install skipped; start manually:\n")
		i.printf("  wsl.exe -d %s -u root -- env FLASHCLI_HOME=%s %s --config %s\n",
			opts.Distro, opts.Home, path.Join(binDir, "flashserver"), opts.ConfigPath)
		if opts.Agent {
			i.printf("  wsl.exe -d %s -u root -- %s --listen 127.0.0.1:0 --control-file %s --service %s --api-url %s\n",
				opts.Distro, path.Join(binDir, "flashserver-agent"), opts.AgentControlFile, opts.ServiceName, agentHealthURL(opts))
		}
		return nil
	}
	if err := stepf(out, 7, total, "Starting flashserver", func() error {
		if err := wslRoot(ctx, opts, "systemctl", "enable", opts.ServiceName); err != nil {
			return err
		}
		return wslRoot(ctx, opts, "systemctl", "restart", opts.ServiceName)
	}); err != nil {
		return err
	}
	if err := stepf(out, 8, total, "Configuring auto-start", func() error {
		if err := createStartupTask(ctx, opts, &i, true); err != nil {
			return err
		}
		if err := writeToWSL(ctx, opts, autostartMarker, []byte(autostart.EnabledMarker(true)), 0o644); err != nil {
			return err
		}
		ensureModelFirewall(ctx, &i)
		if !opts.AgentManaged {
			if err := installWindowsAgent(ctx, opts, &i); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if opts.DryRun {
		return nil
	}
	if err := stepf(out, 9, total, "Checking health", func() error { return waitHealth(ctx, opts.Addr, opts.Token) }); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nFlashServer is running: %s/health\n", clientAPIURL())
	fmt.Fprintf(out, "Token/config: /etc/flashserver/config.json (inside WSL)\n")
	return nil
}

// prepareWSLGuestForInstall is the WSL portion of installWSL's first two steps.
func prepareWSLGuestForInstall(ctx context.Context, opts Options, i *installer, out io.Writer, total int) error {
	if err := preflightWSLLocation(ctx, opts, i); err != nil {
		return err
	}
	if err := stepf(out, 1, total, "Checking WSL", func() error {
		reused, err := checkExistingProductDistroAfterHistory(ctx, opts, i, defaultWSLPolicy)
		if err != nil {
			if !errors.Is(err, errWSLGuestProbe) {
				return err
			}
			if err := recoverOwnedWSLGuest(ctx, opts, i, defaultWSLPolicy, err); err != nil {
				return err
			}
			reused = true
		}
		if reused {
			i.printf("Existing FlashServer WSL2 Guest is usable; reusing it without package installation or upgrade\n")
			return nil
		}
		return ensureWSL(ctx, opts, i)
	}); err != nil {
		return err
	}
	if err := stepf(out, 2, total, "Preparing Ubuntu", func() error { return ensureDistro(ctx, opts, i) }); err != nil {
		return err
	}
	if err := moveDistro(ctx, opts, i); err != nil {
		return err
	}
	if err := verifyOwnedWSLGuest(ctx, opts, i); err != nil {
		return err
	}
	return nil
}

func phaseForSetupStep(name string) string {
	l := strings.ToLower(name)
	switch {
	case strings.Contains(l, "download"), strings.Contains(l, "preparing ubuntu"), strings.Contains(l, "checking wsl"):
		return "preparing"
	case strings.Contains(l, "health"):
		return "checking_health"
	case strings.Contains(l, "start"), strings.Contains(l, "auto-start"):
		return "starting"
	default:
		return "installing"
	}
}

func checkExistingProductDistroAfterHistory(ctx context.Context, opts Options, i *installer, policy wslPolicy) (bool, error) {
	targetSID := i.targetSID
	if targetSID == "" {
		var err error
		targetSID, err = validateWSLTargetIdentity(i)
		if err != nil {
			return false, err
		}
		i.targetSID = targetSID
	}
	probe := probeWSLRuntime(ctx, i)
	if err := checkMachineWSLHistory(ctx, opts, i, policy, targetSID, probe); err != nil {
		return false, err
	}
	if err := checkPendingWSLImportRecord(ctx, opts, i); err != nil {
		return false, err
	}
	return checkExistingProductDistro(ctx, opts, i)
}

// stepf prints a friendly progress line and reports the outcome. The step is
// announced and completed on separate lines so the installer can show the
// detailed output that follows while the step is still running.
func stepf(out io.Writer, n, total int, name string, fn func() error) error {
	activeStep.mu.Lock()
	activeStep.name = name
	activeStep.since = time.Now()
	activeStep.mu.Unlock()
	fmt.Fprintf(out, "[%d/%d] %s ...\n", n, total, name)
	emitPhase(out, phaseForSetupStep(name), n*100/total, name)
	err := fn()
	activeStep.mu.Lock()
	activeStep.name = ""
	activeStep.mu.Unlock()
	if err != nil {
		fmt.Fprintf(out, "[%d/%d] %s ... FAILED\n", n, total, name)
		return err
	}
	fmt.Fprintf(out, "[%d/%d] %s ... ok\n", n, total, name)
	return nil
}

func ensureDistro(ctx context.Context, opts Options, i *installer) error {
	registered, err := queryWSLDistroRegistered(ctx, i, opts.Distro)
	if err != nil {
		return fmt.Errorf("%w: could not read WSL distributions before preparing %q: %v", ErrWSLUnknown, opts.Distro, err)
	}
	if registered {
		_, hasIntent, intentErr := readWSLImportIntent()
		if intentErr != nil {
			return fmt.Errorf("%w: could not inspect the pending Ubuntu import state: %v", ErrWSLUnknown, intentErr)
		}
		if hasIntent {
			recovered, recoveryErr := recoverInterruptedDistroImport(ctx, opts, i)
			if recoveryErr != nil {
				return recoveryErr
			}
			if !recovered {
				return fmt.Errorf("%w: the pending Ubuntu import could not be matched to registered distro %q", ErrWSLUnknown, opts.Distro)
			}
		} else if !distroMarkerOwns(opts.Distro) {
			return fmt.Errorf("%w: WSL distribution %q already exists but FlashServer ownership is not recorded; choose an unused --distro name or restore its FlashServer setup marker", ErrWSLUnknown, opts.Distro)
		}
		if err := verifyOwnedWSLGuest(ctx, opts, i); err != nil {
			return err
		}
		return finishUbuntuImportGuard(i)
	}
	if _, ok, err := readWSLImportIntent(); err != nil {
		return fmt.Errorf("%w: could not inspect a previous Ubuntu import attempt: %v", ErrWSLUnknown, err)
	} else if ok {
		if _, err := recoverInterruptedDistroImport(ctx, opts, i); err != nil {
			return err
		}
		if stillPending, pending, pendingErr := readWSLImportIntent(); pendingErr != nil {
			return fmt.Errorf("%w: could not recheck the previous Ubuntu import attempt: %v", ErrWSLUnknown, pendingErr)
		} else if pending {
			return fmt.Errorf("%w: a previous Ubuntu import attempt for %q remains at stage %s; preserve %s and inspect WSL registration and storage before retrying", ErrWSLUnknown, stillPending.Distro, stillPending.Stage, wslImportIntentPath())
		}
	}
	if err := checkDistroMarker(opts.Distro); err != nil {
		return fmt.Errorf("%w: %v; no WSL distribution was created", ErrWSLUnknown, err)
	}
	if opts.DryRun {
		i.printf("$ wsl.exe --install -d %s\n", opts.Distro)
		return nil
	}
	// flashserver_ubuntu is not a Microsoft Store distro name; import the
	// official Ubuntu rootfs directly under the dedicated name. Test distros
	// (flashserver_test_*) are also not Store names; importing avoids a
	// pointless 90-second `wsl --install` timeout.
	if opts.Distro == "flashserver_ubuntu" || strings.HasPrefix(opts.Distro, "flashserver_test_") {
		i.printf("\nimporting the Ubuntu rootfs as %s\n", opts.Distro)
		if err := importDistroRootfs(ctx, opts, i); err != nil {
			return err
		}
		return markAndVerifyOwnedWSLGuest(ctx, opts, i)
	}
	i.printf("\ninstalling Ubuntu with wsl --install (this may take up to 90 seconds)\n")
	installCtx, cancelInstall := context.WithTimeout(ctx, 90*time.Second)
	err = i.runDiag(installCtx, sysExe("wsl.exe"), "--install", "-d", opts.Distro, "--no-launch")
	cancelInstall()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !wslStatusOK(ctx) {
			return fmt.Errorf("%w: WSL2 must be restarted before %s can be used (%v)", ErrRebootRequired, opts.Distro, err)
		}
		// Store/GitHub downloads can hang with no traffic. Cap the wait and
		// fall back to the official Ubuntu cloud rootfs, imported directly.
		i.printf("\nwsl --install failed or timed out after 90 seconds (%v); importing the Ubuntu rootfs instead\n", err)
		if wslRootWithInstaller(ctx, opts, i, "true") == nil {
			return markAndVerifyOwnedWSLGuest(ctx, opts, i)
		}
		if ierr := importDistroRootfs(ctx, opts, i); ierr != nil {
			return fmt.Errorf("install WSL distro %s: %w (rootfs import: %v)", opts.Distro, err, ierr)
		}
		return markAndVerifyOwnedWSLGuest(ctx, opts, i)
	}
	for deadline := time.Now().Add(10 * time.Minute); time.Now().Before(deadline); {
		if err := wslRootWithInstaller(ctx, opts, i, "true"); err == nil {
			return markAndVerifyOwnedWSLGuest(ctx, opts, i)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	if !wslStatusOK(ctx) {
		return fmt.Errorf("%w: restart Windows, then run Setup again to finish installing %s", ErrRebootRequired, opts.Distro)
	}
	i.printf("WSL distro %s did not become available; importing the Ubuntu rootfs instead\n", opts.Distro)
	if ierr := importDistroRootfs(ctx, opts, i); ierr != nil {
		return fmt.Errorf("WSL distro %s did not become available (rootfs import: %v)", opts.Distro, ierr)
	}
	return markAndVerifyOwnedWSLGuest(ctx, opts, i)
}

func markAndVerifyOwnedWSLGuest(ctx context.Context, opts Options, i *installer) error {
	registered, err := queryWSLDistroRegistered(ctx, i, opts.Distro)
	if err != nil {
		return fmt.Errorf("%w: could not confirm registration of the newly prepared WSL distribution %q: %v; no ownership marker was written", ErrWSLUnknown, opts.Distro, err)
	}
	if !registered {
		return fmt.Errorf("%w: WSL did not register the newly prepared distribution %q; no ownership marker was written", ErrWSLUnknown, opts.Distro)
	}
	intent, hasIntent, intentErr := readWSLImportIntent()
	if intentErr != nil {
		return fmt.Errorf("%w: could not verify Ubuntu import recovery state: %v; no ownership marker was written", ErrWSLUnknown, intentErr)
	}
	if hasIntent {
		if !sameImportIntent(intent, i.targetSID, opts.Distro) {
			return fmt.Errorf("%w: Ubuntu import recovery state does not match the current user and distribution; no ownership marker was written", ErrWSLUnknown)
		}
		actual, err := distroBasePath(ctx, i, opts.Distro)
		if err != nil || !equalWSLPath(actual, intent.TargetPath) {
			return fmt.Errorf("%w: imported distro storage differs from its recovery record (actual=%q expected=%q, query=%v); no ownership marker was written", ErrWSLUnknown, actual, intent.TargetPath, err)
		}
	}
	version, err := queryWSLDistroVersion(ctx, opts.Distro, i)
	if err != nil || version != 2 {
		return fmt.Errorf("%w: newly prepared FlashServer distribution %q could not be verified as WSL2 (version=%d, query=%v); no ownership marker was written", ErrWSLUnknown, opts.Distro, version, err)
	}
	if err := wslRootWithInstaller(ctx, opts, i, "true"); err != nil {
		return fmt.Errorf("%w: newly prepared FlashServer WSL2 Guest failed its root probe; no ownership marker was written: %v", ErrWSLUnknown, err)
	}
	if err := i.writeDistroOwnershipMarker(opts.Distro); err != nil {
		return fmt.Errorf("record FlashServer ownership after preparing WSL distribution %q: %w", opts.Distro, err)
	}
	i.newDistro = true
	if hasIntent {
		if err := clearWSLImportIntent(intent.RunID); err != nil {
			return fmt.Errorf("ownership was recorded for imported WSL distribution %q, but its recovery record could not be cleared: %w", opts.Distro, err)
		}
	}
	if hasIntent {
		return finishUbuntuImportGuard(i, intent.RunID)
	}
	return finishUbuntuImportGuard(i)
}

func (i *installer) writeDistroOwnershipMarker(name string) error {
	if i.writeDistroMarker != nil {
		return i.writeDistroMarker(name)
	}
	return writeDistroMarker(name)
}

func checkExistingProductDistro(ctx context.Context, opts Options, i *installer) (bool, error) {
	registered, err := queryWSLDistroRegistered(ctx, i, opts.Distro)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if distroMarkerOwns(opts.Distro) {
			return false, fmt.Errorf("%w: the recorded FlashServer distribution %q could not be checked because WSL registration listing failed: %v", ErrWSLUnknown, opts.Distro, err)
		}
		// A missing WSL runtime commonly makes this read-only query fail. The
		// channel decision below will distinguish that from an installed Guest.
		return false, nil
	}
	if !registered {
		return false, nil
	}
	if _, hasIntent, intentErr := readWSLImportIntent(); intentErr != nil {
		return false, fmt.Errorf("%w: could not inspect the pending Ubuntu import state: %v", ErrWSLUnknown, intentErr)
	} else if hasIntent {
		recovered, recoveryErr := recoverInterruptedDistroImport(ctx, opts, i)
		if recoveryErr != nil {
			return false, recoveryErr
		}
		if !recovered {
			return false, fmt.Errorf("%w: the pending Ubuntu import could not be matched to registered distro %q", ErrWSLUnknown, opts.Distro)
		}
	}
	if !distroMarkerOwns(opts.Distro) {
		return false, fmt.Errorf("%w: WSL distribution %q already exists but FlashServer ownership is not recorded; Setup did not start or modify it", ErrWSLUnknown, opts.Distro)
	}
	if err := verifyOwnedWSLGuest(ctx, opts, i); err != nil {
		return false, err
	}
	if err := finishUbuntuImportGuard(i); err != nil {
		return false, fmt.Errorf("verified FlashServer WSL Guest, but could not clear the machine-wide import guard: %w", err)
	}
	return true, nil
}

const ubuntuRootfsName = "noble-server-cloudimg-amd64-root.tar.xz"

// ubuntuRootfsBases are tried in order; the first two are China mirrors.
var ubuntuRootfsBases = []string{
	"https://mirrors.tuna.tsinghua.edu.cn/ubuntu-cloud-images/noble/current",
	"https://mirrors.ustc.edu.cn/ubuntu-cloud-images/noble/current",
	"https://cloud-images.ubuntu.com/noble/current",
}

// importDistroRootfs registers the distro from an Ubuntu rootfs tarball. It is
// the fallback for networks where `wsl --install` cannot reach the Store or
// GitHub. WSL accepts the official .tar.xz directly.
func importDistroRootfs(ctx context.Context, opts Options, i *installer) error {
	target := strings.TrimSpace(opts.WSLDir)
	if target == "" {
		target = filepath.Join(os.Getenv("LOCALAPPDATA"), "wsl", opts.Distro)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("invalid WSL directory %q: %w", target, err)
	}
	registered, err := registeredForImport(ctx, i, opts.Distro)
	if err != nil {
		return fmt.Errorf("check WSL registration before import: %w", err)
	}
	if registered {
		return fmt.Errorf("WSL distro %q is already registered; refusing to overwrite it", opts.Distro)
	}
	if intent, ok, err := readWSLImportIntent(); err != nil {
		return fmt.Errorf("inspect prior Ubuntu import recovery state: %w", err)
	} else if ok {
		return fmt.Errorf("a prior Ubuntu import for %q remains unresolved (stage %s); refusing to start another import", intent.Distro, intent.Stage)
	}
	if err := i.prepareWSLLocation(abs); err != nil {
		return err
	}
	rootfs := strings.TrimSpace(opts.DistroRootfs)
	cleanup := func() {}
	if rootfs == "" {
		path, done, err := downloadUbuntuRootfs(ctx, i)
		if err != nil {
			return err
		}
		rootfs, cleanup = path, done
	}
	defer cleanup()
	if err := cancellationErr(ctx, opts); err != nil {
		return err
	}
	if i.targetSID == "" {
		targetSID, err := validateWSLTargetIdentity(i)
		if err != nil {
			return err
		}
		i.targetSID = targetSID
	}
	intent, err := newWSLImportIntent(i.targetSID, opts.Distro, abs)
	if err != nil {
		return err
	}
	if err := writeWSLImportIntent(intent); err != nil {
		return fmt.Errorf("persist Ubuntu import recovery record before running WSL import: %w; no distribution was imported", err)
	}
	if err := beginUbuntuImportGuard(i, intent); err != nil {
		_ = clearWSLImportIntent(intent.RunID)
		return fmt.Errorf("persist machine-wide Ubuntu import guard before running WSL import: %w; no distribution was imported", err)
	}
	intent.Stage = "import-starting"
	if err := writeWSLImportIntent(intent); err != nil {
		return fmt.Errorf("persist Ubuntu import start state: %w; no WSL import was started", err)
	}
	if err := updateUbuntuImportGuard(i, intent); err != nil {
		intent.Stage = "prepared"
		_ = writeWSLImportIntent(intent)
		return fmt.Errorf("persist machine-wide Ubuntu import start state: %w; no WSL import was started", err)
	}
	i.printf("\nimport Ubuntu rootfs into %s\n", abs)
	// Let the import finish even if the UI requests cancellation. An interrupted
	// import can leave a partial VHDX that must never be overwritten on retry.
	i.printf("WSL_IMPORT_BEGIN %s; cancellation will wait for this command to finish\n", abs)
	importErr := i.runDiag(context.WithoutCancel(ctx), sysExe("wsl.exe"), "--import", opts.Distro, abs, rootfs, "--version", "2")
	i.printf("WSL_IMPORT_END %s; result=%v\n", abs, importErr)
	intent.Stage = "import-finished"
	if err := writeWSLImportIntent(intent); err != nil {
		return fmt.Errorf("%w: WSL import command returned %v but its finished state could not be persisted; preserve %s and inspect registration and target storage", ErrWSLUnknown, importErr, wslImportIntentPath())
	}
	if err := updateUbuntuImportGuard(i, intent); err != nil {
		return fmt.Errorf("%w: WSL import command returned %v but its machine recovery state could not be updated; preserve %s and inspect registration and target storage", ErrWSLUnknown, importErr, wslImportIntentPath())
	}
	if cancelErr := cancellationErr(ctx, opts); cancelErr != nil {
		return cancelledImportState(ctx, cancelErr, opts.Distro, abs, i)
	}
	if err := importErr; err != nil {
		return fmt.Errorf("wsl --import %s: %w; existing target files were preserved for inspection", abs, err)
	}
	i.printf("imported WSL distro %s into %s (Ubuntu 24.04 rootfs)\n", opts.Distro, abs)
	return nil
}

func cancelledImportState(ctx context.Context, cancelErr error, name, target string, i *installer) error {
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	registered, err := registeredForImport(checkCtx, i, name)
	if err != nil {
		return fmt.Errorf("%w: WSL import command finished, but registration could not be checked: %v; inspect %s before retrying", cancelErr, err, target)
	}
	if !registered {
		return fmt.Errorf("%w: WSL import command finished without registering %s; inspect %s before retrying", cancelErr, name, target)
	}
	actual, err := distroBasePath(checkCtx, i, name)
	if err != nil {
		return fmt.Errorf("%w: WSL import command finished, but BasePath could not be checked: %v; inspect %s before retrying", cancelErr, err, target)
	}
	if err := verifyWSLLocation(name, actual, target, i); err != nil {
		return fmt.Errorf("%w: WSL import command finished, but storage verification failed: %v; manual inspection required", cancelErr, err)
	}
	return fmt.Errorf("%w: WSL import finished at %s; setup stopped before later steps", cancelErr, actual)
}

func registeredForImport(ctx context.Context, i *installer, name string) (bool, error) {
	output, err := i.runDiagOutput(ctx, sysExe("wsl.exe"), "--list", "--quiet")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(normalizeDiagnostic(output)), "\n") {
		if strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "\uFEFF")), name) {
			return true, nil
		}
	}
	return false, nil
}

func (i *installer) prepareWSLLocation(path string) error {
	if i.prepareLocation != nil {
		return i.prepareLocation(path)
	}
	return prepareWSLLocation(path)
}

func prepareWSLLocation(abs string) error {
	info, err := os.Lstat(abs)
	if err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("WSL target %s is not a regular directory", abs)
		}
		entries, readErr := os.ReadDir(abs)
		if readErr != nil {
			return fmt.Errorf("read WSL target %s: %w", abs, readErr)
		}
		if len(entries) != 0 {
			return fmt.Errorf("WSL target %s is not empty; refusing to overwrite it", abs)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect WSL target %s: %w", abs, err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return fmt.Errorf("create WSL target %s: %w", abs, err)
	}
	probe, err := os.CreateTemp(abs, ".flashserver-write-check-*")
	if err != nil {
		return fmt.Errorf("WSL target %s is not writable: %w", abs, err)
	}
	name := probe.Name()
	if err := probe.Close(); err != nil {
		return fmt.Errorf("close WSL target write probe: %w", err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("remove WSL target write probe: %w", err)
	}
	return nil
}

func downloadUbuntuRootfs(ctx context.Context, i *installer) (string, func(), error) {
	dir, err := os.MkdirTemp("", "flashserver-ubuntu-rootfs-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	dest := filepath.Join(dir, ubuntuRootfsName)
	client := &http.Client{}
	var lastErr error
	for _, base := range ubuntuRootfsBases {
		url := strings.TrimRight(base, "/") + "/" + ubuntuRootfsName
		for attempt := 1; attempt <= 2; attempt++ {
			i.printf("\ndownload Ubuntu rootfs: %s\n", url)
			if err := fetchRootfs(ctx, client, url, dest, i); err == nil {
				return dest, cleanup, nil
			} else {
				lastErr = err
				i.printf("warn: download failed: %v\n", err)
			}
			select {
			case <-ctx.Done():
				cleanup()
				return "", nil, ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	cleanup()
	return "", nil, fmt.Errorf("download Ubuntu rootfs: %w", lastErr)
}

func fetchRootfs(ctx context.Context, client *http.Client, url, dest string, i *installer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "flashcli/"+version.Version)
	req.Header.Set("Accept", "*/*")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	total := resp.ContentLength
	var written, lastReport int64
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			written += int64(n)
			if total > 0 && written-lastReport >= 32<<20 {
				lastReport = written
				i.printf("download Ubuntu rootfs: %d/%d MiB\n", written>>20, total>>20)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if total > 0 && written != total {
		return fmt.Errorf("incomplete download (%d/%d bytes)", written, total)
	}
	if written < 100<<20 {
		return fmt.Errorf("downloaded rootfs is too small (%d bytes)", written)
	}
	return nil
}

// preflightWSLLocation rejects unsupported explicit moves before WSL provisioning.
func preflightWSLLocation(ctx context.Context, opts Options, i *installer) error {
	if strings.TrimSpace(opts.WSLDir) == "" || opts.WSLDirDefault || opts.DryRun {
		return nil
	}
	registered, err := queryWSLDistroRegistered(ctx, i, opts.Distro)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !knownEmptyWSLListFailure(err) {
			return fmt.Errorf("%w: cannot check WSL registration before evaluating --wsl-dir: %v", ErrWSLUnknown, err)
		}
		if err := verifyCleanWSLInstallTarget(ctx, opts, i); err != nil {
			return err
		}
		i.printf("WSL registration listing is unavailable on a verified unowned target; continuing first-install provisioning\n")
		return nil
	}
	if !registered {
		return nil
	}
	current, err := distroBasePath(ctx, i, opts.Distro)
	if err != nil {
		return fmt.Errorf("%w: cannot check WSL BasePath before evaluating --wsl-dir: %v", ErrWSLUnknown, err)
	}
	target, err := filepath.Abs(strings.TrimSpace(opts.WSLDir))
	if err != nil {
		return fmt.Errorf("invalid requested WSL directory: %w", err)
	}
	if !equalWSLPath(current, target) && opts.Distro != "flashserver_ubuntu" {
		return fmt.Errorf("%w: explicit relocation of existing distribution %s is unsupported; current=%s requested=%s; no WSL installation was started", ErrWSLUnknown, opts.Distro, current, target)
	}
	if !equalWSLPath(current, target) && !distroMarkerOwns(opts.Distro) {
		return fmt.Errorf("%w: distribution %s has no trusted FlashServer ownership record; no WSL installation was started", ErrWSLUnknown, opts.Distro)
	}
	return nil
}

// verifyCleanWSLInstallTarget is read-only. A failed WSL listing is not proof
// that the target is absent; its records and registration must agree first.
func verifyCleanWSLInstallTarget(ctx context.Context, opts Options, i *installer) error {
	sid, err := validateWSLTargetIdentity(i)
	if err != nil {
		return err
	}
	i.targetSID = sid
	if err := checkDistroMarker(opts.Distro); err != nil {
		return fmt.Errorf("%w: WSL ownership marker is unreadable or conflicts with %q: %v", ErrWSLUnknown, opts.Distro, err)
	}
	if readDistroMarker() != "" {
		return fmt.Errorf("%w: an owned WSL distribution is recorded but its registration cannot be listed", ErrWSLUnknown)
	}
	keepalive := WindowsStatePath("wsl-keepalive.vbs")
	if info, err := os.Lstat(keepalive); err == nil {
		if !info.Mode().IsRegular() || legacyDistroFromKeepalive() == "" {
			return fmt.Errorf("%w: an existing WSL keepalive record cannot be verified", ErrWSLUnknown)
		}
		return fmt.Errorf("%w: a legacy FlashServer distribution is recorded but its registration cannot be listed", ErrWSLUnknown)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("%w: cannot inspect the WSL keepalive record: %v", ErrWSLUnknown, err)
	}
	if record, present, err := readWSLInstallRecord(); err != nil {
		return fmt.Errorf("%w: WSL install recovery state cannot be read: %v", ErrWSLUnknown, err)
	} else if present && (record.Stage != "preflight-failed" || !strings.EqualFold(record.TargetSID, sid)) {
		return fmt.Errorf("%w: WSL install recovery state is unresolved (stage=%s, target=%s)", ErrWSLUnknown, record.Stage, record.TargetSID)
	}
	if _, present, err := readWSLImportIntent(); err != nil || present {
		return fmt.Errorf("%w: Ubuntu import recovery state exists or cannot be read (read=%v)", ErrWSLUnknown, err)
	}
	if guard, present, err := readMachineWSLGuard(i); err != nil {
		return fmt.Errorf("%w: machine WSL recovery state cannot be read: %v", ErrWSLUnknown, err)
	} else if present && (guard.Stage != "preflight-failed" || !strings.EqualFold(guard.TargetSID, sid)) {
		return fmt.Errorf("%w: machine WSL recovery state is unresolved (stage=%s, target=%s)", ErrWSLUnknown, guard.Stage, guard.TargetSID)
	}
	registered, err := resetTargetDistroRegistered(ctx, i, opts.Distro)
	if err != nil || registered {
		return fmt.Errorf("%w: target WSL registration exists or cannot be verified (registered=%v read=%v)", ErrWSLUnknown, registered, err)
	}
	packageState, err := queryWSLAppxState(ctx, i, sid)
	if err != nil || packageState.present && !packageState.healthy {
		return fmt.Errorf("%w: WSL package state is unknown or unhealthy (%s, read=%v)", ErrWSLUnknown, packageState.detail, err)
	}
	return ctx.Err()
}

// moveDistro verifies the requested location. It never unregisters a distro.
func moveDistro(ctx context.Context, opts Options, i *installer) error {
	if strings.TrimSpace(opts.WSLDir) == "" {
		return nil
	}
	target, err := filepath.Abs(strings.TrimSpace(opts.WSLDir))
	if err != nil {
		return fmt.Errorf("invalid requested WSL directory: %w", err)
	}
	current, err := distroBasePath(ctx, i, opts.Distro)
	if err != nil {
		return fmt.Errorf("cannot verify current WSL storage for %s: %w", opts.Distro, err)
	}
	if equalWSLPath(current, target) {
		return verifyWSLLocation(opts.Distro, current, target, i)
	}
	if opts.WSLDirDefault && !i.newDistro {
		i.printf("Reusing existing WSL distribution %s at BasePath %s; suggested directory %s applies only to new distributions\n", opts.Distro, current, target)
		return nil
	}
	if !i.newDistro && opts.Distro != "flashserver_ubuntu" {
		return fmt.Errorf("%w: explicit relocation of existing distribution %s is unsupported; current=%s requested=%s", ErrWSLUnknown, opts.Distro, current, target)
	}
	if !i.newDistro && !distroMarkerOwns(opts.Distro) {
		return fmt.Errorf("%w: distribution %s has no trusted FlashServer ownership record; refusing to move it", ErrWSLUnknown, opts.Distro)
	}
	if err := i.prepareWSLLocation(target); err != nil {
		return err
	}
	if err := cancellationErr(ctx, opts); err != nil {
		return err
	}
	if opts.DryRun {
		i.printf("$ wsl.exe --terminate %s; wsl.exe --manage %s --move %s\n", opts.Distro, opts.Distro, target)
		return nil
	}
	// WSL 3.x exits non-zero from `wsl --help` while still printing the full
	// command list, so the command list is the source of truth for support.
	help, _ := i.runDiagOutput(ctx, sysExe("wsl.exe"), "--help")
	if !hasHelpOption(help, "--manage") || !hasHelpOption(help, "--move") {
		return fmt.Errorf("WSL CLI does not confirm --manage --move support; current=%s requested=%s", current, target)
	}
	if err := i.runDiag(ctx, sysExe("wsl.exe"), "--terminate", opts.Distro); err != nil {
		i.printf("warn: target-only terminate returned %v; trying the move without affecting other distributions\n", err)
	}
	if err := cancellationErr(ctx, opts); err != nil {
		return err
	}
	// A cancellation request must not kill wsl.exe while it is moving a VHDX.
	// The caller stops the remaining installation after this command returns.
	moveCtx := context.WithoutCancel(ctx)
	i.printf("WSL_MOVE_BEGIN %s -> %s; cancellation will wait for this command to finish\n", current, target)
	moveErr := i.runDiag(moveCtx, sysExe("wsl.exe"), "--manage", opts.Distro, "--move", target)
	i.printf("WSL_MOVE_END %s -> %s; result=%v\n", current, target, moveErr)
	if cancelErr := cancellationErr(ctx, opts); cancelErr != nil {
		return cancelledMoveState(ctx, cancelErr, opts.Distro, current, target, i)
	}
	if moveErr != nil {
		observed, queryErr := distroBasePath(ctx, i, opts.Distro)
		if queryErr != nil {
			return fmt.Errorf("target-only move failed (%v) and registration is uncertain: %w", moveErr, queryErr)
		}
		if equalWSLPath(observed, target) {
			return verifyWSLLocation(opts.Distro, observed, target, i)
		}
		if !equalWSLPath(observed, current) {
			return fmt.Errorf("target-only move failed and BasePath changed unexpectedly to %s; manual inspection required", observed)
		}
		entries, readErr := os.ReadDir(target)
		if readErr != nil {
			return fmt.Errorf("target-only move failed and destination cannot be inspected: %w", readErr)
		}
		if len(entries) > 0 {
			return fmt.Errorf("target-only move failed and destination contains files; manual inspection required: %s", target)
		}
		if !opts.AllowGlobalWSLShutdown {
			return fmt.Errorf("target-only WSL move failed (%v); current=%s requested=%s; global shutdown was not authorized", moveErr, current, target)
		}
		if err := cancellationErr(ctx, opts); err != nil {
			return err
		}
		i.printf("global WSL shutdown was explicitly authorized; stopping all WSL distributions before one move retry\n")
		if err := i.runDiag(moveCtx, sysExe("wsl.exe"), "--shutdown"); err != nil {
			return fmt.Errorf("authorized global WSL shutdown failed: %w", err)
		}
		if err := cancellationErr(ctx, opts); err != nil {
			return err
		}
		beforeRetry, err := distroBasePath(ctx, i, opts.Distro)
		if err != nil || !equalWSLPath(beforeRetry, current) {
			return fmt.Errorf("WSL registration changed before the authorized move retry: current=%s observed=%s query error=%v; manual inspection required", current, beforeRetry, err)
		}
		if err := i.prepareWSLLocation(target); err != nil {
			return fmt.Errorf("WSL target changed before the authorized move retry: %w", err)
		}
		if err := cancellationErr(ctx, opts); err != nil {
			return err
		}
		i.printf("WSL_MOVE_BEGIN %s -> %s; authorized retry; cancellation will wait for this command to finish\n", current, target)
		err = i.runDiag(moveCtx, sysExe("wsl.exe"), "--manage", opts.Distro, "--move", target)
		i.printf("WSL_MOVE_END %s -> %s; authorized retry result=%v\n", current, target, err)
		if cancelErr := cancellationErr(ctx, opts); cancelErr != nil {
			return cancelledMoveState(ctx, cancelErr, opts.Distro, current, target, i)
		}
		if err != nil {
			return fmt.Errorf("WSL move failed after authorized shutdown: %w; verify registered path before retrying", err)
		}
	}
	actual, err := distroBasePath(ctx, i, opts.Distro)
	if err != nil {
		return fmt.Errorf("WSL move returned success but registration could not be verified: %w", err)
	}
	return verifyWSLLocation(opts.Distro, actual, target, i)
}

func cancelledMoveState(ctx context.Context, cancelErr error, name, source, target string, i *installer) error {
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	actual, err := distroBasePath(checkCtx, i, name)
	if err != nil {
		return fmt.Errorf("%w: WSL move command finished, but BasePath could not be checked: %v; manual inspection required", cancelErr, err)
	}
	if equalWSLPath(actual, target) {
		if err := verifyWSLLocation(name, actual, target, i); err != nil {
			return fmt.Errorf("%w: WSL move command finished at %s but storage verification failed: %v; manual inspection required", cancelErr, actual, err)
		}
		return fmt.Errorf("%w: WSL move finished at requested path %s; setup stopped before later steps", cancelErr, actual)
	}
	if equalWSLPath(actual, source) {
		return fmt.Errorf("%w: WSL move command finished; registered path remains %s; inspect destination %s before retrying", cancelErr, actual, target)
	}
	return fmt.Errorf("%w: WSL move command finished at unexpected path %s; manual inspection required", cancelErr, actual)
}

func distroBasePath(ctx context.Context, i *installer, name string) (string, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	script := "Get-ChildItem 'HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Lxss' -ErrorAction Stop | Get-ItemProperty | Select-Object DistributionName,BasePath | ConvertTo-Json -Compress"
	output, err := i.runDiagOutput(queryCtx, sysExe("powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
	if err != nil {
		return "", err
	}
	type registration struct {
		DistributionName string
		BasePath         string
	}
	var entries []registration
	if json.Unmarshal(output, &entries) != nil {
		var entry registration
		if err := json.Unmarshal(output, &entry); err != nil {
			return "", err
		}
		entries = []registration{entry}
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.DistributionName, name) && entry.BasePath != "" {
			return entry.BasePath, nil
		}
	}
	return "", fmt.Errorf("registered BasePath for %s not found", name)
}

func equalWSLPath(a, b string) bool {
	clean := func(p string) string { return strings.TrimPrefix(filepath.Clean(p), `\\?\`) }
	return strings.EqualFold(clean(a), clean(b))
}
func verifyWSLLocation(name, actual, target string, i *installer) error {
	if !equalWSLPath(actual, target) {
		return fmt.Errorf("WSL storage mismatch for %s: actual=%s requested=%s", name, actual, target)
	}
	if _, err := os.Stat(filepath.Join(actual, "ext4.vhdx")); err != nil {
		return fmt.Errorf("WSL storage for %s reports %s but ext4.vhdx is not verified: %w", name, actual, err)
	}
	i.printf("verified WSL storage for %s: %s\n", name, actual)
	return nil
}

func ensureSystemd(ctx context.Context, opts Options, i *installer) error {
	script := "grep -q '^systemd=true' /etc/wsl.conf 2>/dev/null || printf '[boot]\\nsystemd=true\\n' >> /etc/wsl.conf"
	if opts.DryRun {
		i.printf("$ wsl.exe -d %s -u root -- sh -c %q\n", opts.Distro, script)
		return nil
	}
	if err := wslRoot(ctx, opts, "sh", "-c", script); err != nil {
		return err
	}
	// A changed wsl.conf needs a distro restart before systemd is available.
	// "degraded" means systemd is up (some unit failed), so do not restart for
	// it: terminating here races the next WSL command on cold-start.
	if systemdUsable(ctx, opts) {
		return nil
	}
	i.printf("systemd is not running; restarting %s\n", opts.Distro)
	_ = exec.CommandContext(ctx, sysExe("wsl.exe"), "--terminate", opts.Distro).Run()
	return waitWSL(ctx, opts)
}

// systemdUsable reports whether systemd is already running inside the distro.
// systemctl exits 1 for "degraded" and "starting", which are still usable.
func systemdUsable(ctx context.Context, opts Options) bool {
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, sysExe("wsl.exe"), "-d", opts.Distro, "-u", "root", "--", "systemctl", "is-system-running")
	out, err := cmd.Output()
	state := strings.TrimSpace(string(out))
	if state != "" {
		fmt.Fprintf(diag, "systemd state: %s\n", state)
	}
	if err == nil {
		return true
	}
	switch state {
	case "degraded", "starting", "initializing", "maintenance":
		return true
	}
	return false
}

// installBundleSource installs the packaged flashcli-bundle wheel into WSL and
// points ~/.flashcli/install.env at it. This avoids requiring GitHub/git access
// from WSL when a bundle venv is created, and avoids building the source in
// place under the root-owned /usr/local/share/flashcli tree.
func installBundleSource(ctx context.Context, opts Options, i *installer) error {
	const destDir = "/usr/local/share/flashcli"
	if wheel := bundleWheel(opts.BinDir); wheel != "" {
		if err := validateWheel(wheel); err != nil {
			return err
		}
		name := filepath.Base(wheel)
		if err := copyToWSL(ctx, opts, wheel, path.Join(destDir, name)); err != nil {
			return err
		}
		spec := destDir + "/" + name + "[infer]"
		if err := writeBundleSpecWSL(ctx, opts, spec); err != nil {
			return err
		}
		i.printf("bundled flashcli-bundle wheel: %s\n", spec)
		return nil
	}
	src := filepath.Join(opts.BinDir, "flashcli-bundle.tar.gz")
	if _, err := os.Stat(src); err != nil {
		i.printf("warn: %s not found; bundle venvs fall back to FLASHCLI_INSTALL_REPO\n", src)
		return nil
	}
	tarPath := path.Join(destDir, "flashcli-bundle.tar.gz")
	if err := copyToWSL(ctx, opts, src, tarPath); err != nil {
		return err
	}
	extract := "mkdir -p " + shellQuote(destDir) + " && tar -xzf " + shellQuote(tarPath) + " -C " + shellQuote(destDir)
	if err := wslRoot(ctx, opts, "sh", "-c", extract); err != nil {
		return fmt.Errorf("extract flashcli-bundle: %w", err)
	}
	spec := destDir + "/flashcli-bundle[infer]"
	if err := writeBundleSpecWSL(ctx, opts, spec); err != nil {
		return err
	}
	i.printf("bundled flashcli-bundle source: %s\n", spec)
	return nil
}

// writeBundleSpecWSL writes FLASHCLI_BUNDLE_PIP_SPEC into install.env in WSL.
func writeBundleSpecWSL(ctx context.Context, opts Options, spec string) error {
	envFile := path.Join(opts.Home, "install.env")
	envLine := "FLASHCLI_BUNDLE_PIP_SPEC=" + spec
	merge := "mkdir -p " + shellQuote(path.Dir(envFile)) + " && { grep -v '^FLASHCLI_BUNDLE_PIP_SPEC=' " +
		shellQuote(envFile) + " 2>/dev/null || true; printf '%s\\n' " + shellQuote(envLine) +
		"; } > " + shellQuote(envFile+".tmp") + " && mv " + shellQuote(envFile+".tmp") + " " + shellQuote(envFile)
	if err := wslRoot(ctx, opts, "sh", "-c", merge); err != nil {
		return fmt.Errorf("write install.env: %w", err)
	}
	return nil
}

func copyToWSL(ctx context.Context, opts Options, src, dest string) error {
	if opts.DryRun {
		fmt.Fprintf(os.Stdout, "$ install %s -> %s (WSL %s)\n", src, dest, opts.Distro)
		return nil
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := copyToWSLOnce(ctx, opts, src, dest); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if attempt < 2 {
			// A cold-starting distro can reject the first invocation.
			_ = wslRoot(ctx, opts, "true")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	}
	return fmt.Errorf("copy %s -> %s: %w", src, dest, lastErr)
}

func copyToWSLOnce(ctx context.Context, opts Options, src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	defer f.Close()
	script := "mkdir -p " + shellQuote(path.Dir(dest)) + " && cat > " + shellQuote(dest+".tmp") + " && chmod 755 " + shellQuote(dest+".tmp") + " && mv -f " + shellQuote(dest+".tmp") + " " + shellQuote(dest)
	cmd := exec.CommandContext(ctx, sysExe("wsl.exe"), "-d", opts.Distro, "-u", "root", "--", "sh", "-c", script)
	cmd.Stdin = f
	cmd.Stdout = diag
	cmd.Stderr = diag
	return cmd.Run()
}

func writeToWSL(ctx context.Context, opts Options, dest string, data []byte, mode os.FileMode) error {
	script := "mkdir -p " + shellQuote(path.Dir(dest)) + " && cat > " + shellQuote(filepath.ToSlash(dest)) + " && chmod " + fmt.Sprintf("%o", mode) + " " + shellQuote(dest)
	cmd := exec.CommandContext(ctx, sysExe("wsl.exe"), "-d", opts.Distro, "-u", "root", "--", "sh", "-c", script)
	cmd.Stdin = strings.NewReader(string(data))
	cmd.Stdout = diag
	cmd.Stderr = diag
	if opts.DryRun {
		fmt.Fprintf(os.Stdout, "$ write %s (WSL %s)\n", dest, opts.Distro)
		return nil
	}
	return cmd.Run()
}

func wslRoot(ctx context.Context, opts Options, name string, args ...string) error {
	return wslRootWithInstaller(ctx, opts, nil, name, args...)
}

func wslRootOutput(ctx context.Context, opts Options, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, sysExe("wsl.exe"), append([]string{"-d", opts.Distro, "-u", "root", "--", name}, args...)...)
	hideConsole(cmd)
	out, err := cmd.Output()
	if len(out) > 0 {
		_, _ = diag.Write(normalizeDiagnostic(out))
	}
	return out, err
}

func wslRootCombinedOutputWithInstaller(ctx context.Context, opts Options, i *installer, name string, args ...string) ([]byte, error) {
	base := []string{"-d", opts.Distro, "-u", "root", "--", name}
	var out []byte
	var err error
	if i != nil && i.runner != nil {
		out, err = i.runner(ctx, sysExe("wsl.exe"), append(base, args...)...)
	} else {
		cmd := exec.CommandContext(ctx, sysExe("wsl.exe"), append(base, args...)...)
		hideConsole(cmd)
		out, err = cmd.CombinedOutput()
	}
	out = normalizeDiagnostic(out)
	if len(out) > 0 {
		_, _ = diag.Write(out)
	}
	return out, err
}

var wslRefreshReadUnitFile = wslRootOutput
var wslRefreshWriteUnitFile = func(ctx context.Context, opts Options, path string, data []byte) error {
	return writeToWSL(ctx, opts, path, data, 0o644)
}
var wslRefreshSystemctl = wslRoot
var wslRefreshRemoveFile = func(ctx context.Context, opts Options, path string) error {
	return wslRoot(ctx, opts, "rm", "-f", path)
}

func refreshWSLDeviceID(ctx context.Context, env Env, opts Options, out io.Writer) error {
	storePath := windowsDeviceStorePath()
	facts := deviceTargetFacts(ctx, "linux", env.Arch)
	if opts.PreviewDeviceID {
		return previewDeviceIDRefresh(storePath, facts, out)
	}
	preview, err := device.PreviewRefreshIdentity(storePath, facts)
	if err != nil {
		return fmt.Errorf("refresh device identity: %w", err)
	}
	if !preview.Changed {
		fmt.Fprintln(out, "Device identity unchanged; refresh skipped.")
		printDeviceIDRefreshResult(out, false)
		return nil
	}
	// Validate/prepare the WSL unit before mutating the store or restarting.
	// The store is written last so any earlier failure leaves Changed=true for
	// a safe retry.
	unitPath := "/etc/systemd/system/" + opts.ServiceName + ".service"
	blob, err := wslRefreshReadUnitFile(ctx, opts, "cat", unitPath)
	if err != nil {
		return fmt.Errorf("read WSL service unit %s: %w", unitPath, err)
	}
	unit := replaceSystemdUnitDeviceID(string(blob), preview.DerivedID)
	if err := wslRefreshWriteUnitFile(ctx, opts, unitPath, []byte(unit)); err != nil {
		return fmt.Errorf("update WSL service unit %s: %w", unitPath, err)
	}
	home := strings.TrimSpace(opts.Home)
	if home == "" || strings.ContainsAny(home, `:\`) {
		home = readWSLServerHome(ctx, opts)
		if !safeWSLDataPath(home) {
			home = defaultWSLServerHome
		}
	}
	if err := wslRefreshRemoveFile(ctx, opts, path.Join(home, "flashserver", "model-aliases.json")); err != nil {
		// Best effort: a missing alias cache must not fail the refresh.
		_ = err
	}
	if err := wslRefreshSystemctl(ctx, opts, "daemon-reload"); err != nil {
		return fmt.Errorf("reload systemd units in WSL: %w", err)
	}
	if !opts.AgentManaged {
		if err := wslRefreshSystemctl(ctx, opts, "restart", opts.ServiceName); err != nil {
			return fmt.Errorf("restart flashserver in WSL: %w", err)
		}
	}
	rec, _, err := device.RefreshIdentity(ctx, storePath, facts)
	if err != nil {
		return fmt.Errorf("refresh device identity: %w", err)
	}
	if rec.DeviceID != preview.DerivedID {
		return fmt.Errorf("refresh device identity: derived id changed during refresh (%s != %s)", rec.DeviceID, preview.DerivedID)
	}
	printDeviceIDRefreshResult(out, true)
	if opts.AgentManaged {
		// The Windows Agent restarts the WSL service through its adapter after
		// setup returns; the unit env and daemon-reload are already updated.
		fmt.Fprintln(out, "Device identity refreshed; flashserver restart deferred to Agent.")
		return nil
	}
	fmt.Fprintln(out, "Device identity refreshed; flashserver restarted in WSL.")
	return nil
}

func readWSLUnitDeviceID(ctx context.Context, opts Options) string {
	out, err := wslRootOutput(ctx, opts, "cat", "/etc/systemd/system/"+opts.ServiceName+".service")
	if err != nil {
		return ""
	}
	return systemdUnitDeviceID(string(out))
}

func wslRootWithInstaller(ctx context.Context, opts Options, i *installer, name string, args ...string) error {
	base := []string{"-d", opts.Distro, "-u", "root", "--", name}
	var out []byte
	var err error
	if i != nil && i.runner != nil {
		out, err = i.runner(ctx, sysExe("wsl.exe"), append(base, args...)...)
	} else {
		cmd := exec.CommandContext(ctx, sysExe("wsl.exe"), append(base, args...)...)
		hideConsole(cmd)
		out, err = cmd.CombinedOutput()
	}
	if len(out) > 0 {
		_, _ = diag.Write(normalizeDiagnostic(out))
	}
	return err
}

// waitWSL blocks until the distro accepts a trivial command. A cold WSL
// service rejects the first invocations, which used to make uninstall a no-op.
// installWindowsAgent installs the Windows-side control agent as a hidden
// logon task. The agent is a guard process; the runtime itself stays in WSL.
func installWindowsAgent(ctx context.Context, opts Options, i *installer) error {
	if !opts.Agent {
		return nil
	}
	dir := WindowsStatePath("agent")
	if dir == "" {
		return fmt.Errorf("LOCALAPPDATA is not set")
	}
	if !opts.DryRun {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	dest := filepath.Join(dir, "flashserver-agent.exe")
	src := filepath.Join(opts.BinDir, "flashserver-agent-windows-"+i.env.Arch+".exe")
	if _, err := os.Stat(src); err != nil {
		alt := filepath.Join(opts.BinDir, "flashserver-agent.exe")
		if _, aerr := os.Stat(alt); aerr != nil {
			return fmt.Errorf("missing %s or %s; include the Windows agent in the installer payload", src, alt)
		}
		src = alt
	}
	i.printf("install agent %s -> %s\n", src, dest)
	task := "flashserver-agent"
	if !opts.DryRun {
		// Stop the previous resident agent before replacing its executable;
		// Windows keeps the image locked while the process is running.
		_ = exec.CommandContext(ctx, sysExe("schtasks.exe"), "/End", "/TN", task).Run()
		_ = exec.CommandContext(ctx, sysExe("taskkill.exe"), "/F", "/IM", "flashserver-agent.exe").Run()
		time.Sleep(500 * time.Millisecond)
		if err := copyWindowsFile(src, dest); err != nil {
			return err
		}
	}

	control := filepath.Join(dir, "control.json")
	ps1 := filepath.Join(dir, "flashserver-agent.ps1")
	vbs := filepath.Join(dir, "flashserver-agent.vbs")
	apiURL := agentAPIURL(opts)
	setupExe, _ := os.Executable()
	if !opts.DryRun {
		args := []string{
			"--listen", "127.0.0.1:0",
			"--control-file", control,
			"--service", opts.ServiceName,
			"--backend", "wsl",
			"--distro", opts.Distro,
			"--api-url", apiURL,
		}
		args = append(args, agentWindowsArgList(opts, setupExe)...)
		// Keep the VBScript line short and put the real command in a PowerShell
		// script. The script is UTF-8 with BOM so Chinese user paths survive.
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

	command := `wscript.exe //B "` + vbs + `"`
	i.printf("create Windows logon task %s: %s\n", task, command)
	if opts.DryRun {
		return nil
	}
	user, err := currentUserQualified()
	if err != nil {
		return fmt.Errorf("resolve agent logon task user: %w", err)
	}
	args := []string{"/Create", "/F", "/SC", "ONLOGON", "/TN", task, "/TR", command}
	if user != "" {
		args = append(args, "/RU", user, "/IT")
	}
	cmd := exec.CommandContext(ctx, sysExe("schtasks.exe"), args...)
	cmd.Stdout = diag
	cmd.Stderr = diag
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("create agent logon task: %w", err)
	}
	if err := exec.CommandContext(ctx, sysExe("schtasks.exe"), "/Run", "/TN", task).Run(); err != nil {
		i.printf("warn: could not start agent logon task %s: %v\n", task, err)
	}
	return nil
}

// agentWindowsArgList forwards the setup layout to the Windows Agent. The Agent
// cannot discover a sibling setup binary because it lives under LOCALAPPDATA,
// so the exact payload path is passed explicitly.
func agentWindowsArgList(opts Options, setupExe string) []string {
	var args []string
	add := func(flagName, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		args = append(args, flagName, value)
	}
	add("--setup-bin", setupExe)
	add("--install-bin-dir", opts.BinDir)
	add("--prefix", opts.Prefix)
	add("--home", opts.Home)
	add("--user", opts.User)
	add("--config", opts.ConfigPath)
	add("--addr", opts.Addr)
	add("--min-compatible", opts.MinCompatible)
	add("--control-file-mode", opts.AgentControlFileMode)
	add("--control-file-group", opts.AgentControlFileGroup)
	return args
}

// winQuoteArg renders one Windows command-line argument. Start-Process joins
// -ArgumentList items with spaces and does not quote them itself, so paths such
// as "C:\Program Files\..." must already carry double quotes.
func winQuoteArg(arg string) string {
	if arg == "" {
		return `""`
	}
	// Quote a trailing backslash too: it must be doubled before the closing
	// quote when Start-Process assembles the command line.
	if !strings.ContainsAny(arg, " \t\"") && !strings.HasSuffix(arg, "\\") {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range arg {
		switch r {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes*2+1))
			b.WriteByte('"')
			slashes = 0
		default:
			b.WriteString(strings.Repeat(`\`, slashes))
			slashes = 0
			b.WriteRune(r)
		}
	}
	b.WriteString(strings.Repeat(`\`, slashes*2))
	b.WriteByte('"')
	return b.String()
}

// windowsAgentWatchdogScript supervises the per-user Agent. The old wrapper
// only restarted an Agent that exited; this loop also probes the loopback
// /health endpoint and kills an Agent that is alive but wedged.
func windowsAgentWatchdogScript(exe, control string, args []string) string {
	ps := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = ps(winQuoteArg(arg))
	}
	var b strings.Builder
	b.WriteString("while ($true) {\r\n")
	b.WriteString("  $p = Start-Process -FilePath " + ps(exe) +
		" -ArgumentList @(" + strings.Join(quoted, ", ") +
		") -PassThru -WindowStyle Hidden\r\n")
	b.WriteString("  $bad = 0\r\n")
	b.WriteString("  while (-not $p.HasExited) {\r\n")
	b.WriteString("    Start-Sleep -Seconds 10\r\n")
	b.WriteString("    try { $p.Refresh() } catch { break }\r\n")
	b.WriteString("    if ($p.HasExited) { break }\r\n")
	b.WriteString("    try {\r\n")
	b.WriteString("      $c = Get-Content -Raw -LiteralPath " + ps(control) + " | ConvertFrom-Json\r\n")
	b.WriteString("      Invoke-RestMethod -Uri ($c.control_url + '/health') -TimeoutSec 3 | Out-Null\r\n")
	b.WriteString("      $bad = 0\r\n")
	b.WriteString("    } catch { $bad += 1 }\r\n")
	b.WriteString("    if ($bad -ge 6) {\r\n")
	b.WriteString("      Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue\r\n")
	b.WriteString("    }\r\n")
	b.WriteString("  }\r\n")
	b.WriteString("  Start-Sleep -Seconds 3\r\n")
	b.WriteString("}\r\n")
	return b.String()
}

// writeUTF16LE writes a Windows Script Host file with a UTF-16LE BOM so paths
// containing non-ASCII user names are read correctly by wscript.exe.
func writeUTF16LE(path, text string) error {
	units := utf16.Encode([]rune(text))
	buf := make([]byte, 2+len(units)*2)
	buf[0], buf[1] = 0xFF, 0xFE
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[2+i*2:], u)
	}
	return os.WriteFile(path, buf, 0o644)
}

func copyWindowsFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	var out *os.File
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, err = os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func agentAPIURL(opts Options) string {
	addr := strings.TrimSpace(opts.Addr)
	if addr == "" {
		addr = "127.0.0.1:8790"
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		addr = "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	if strings.HasPrefix(addr, "[::]:") {
		addr = "127.0.0.1:" + strings.TrimPrefix(addr, "[::]:")
	}
	return "http://" + addr
}

func waitWSL(ctx context.Context, opts Options) error {
	deadline := time.Now().Add(60 * time.Second)
	var lastErr error
	for {
		if err := wslRoot(ctx, opts, "true"); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("WSL distro %s is not responding: %v; run `wsl -d %s` once and retry", opts.Distro, lastErr, opts.Distro)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func createStartupTask(ctx context.Context, opts Options, i *installer, runNow bool) error {
	task := "flashserver-wsl"
	user, err := currentUserQualified()
	if err != nil {
		return fmt.Errorf("resolve the verified setup token account for the WSL logon task: %w", err)
	}
	vbs, err := wslKeepaliveScript(opts)
	if err != nil {
		return err
	}
	command := `wscript.exe //B "` + vbs + `"`
	i.printf("create Windows logon task %s (%s): %s\n", task, user, command)
	if opts.DryRun {
		return nil
	}
	// WSL distros are registered per user, so a SYSTEM/boot task cannot start
	// them (schtasks last result 0xFFFFFFFF). Run at logon in the user's session.
	args := []string{"/Create", "/F", "/SC", "ONLOGON", "/TN", task, "/TR", command}
	args = append(args, "/RU", user, "/IT")
	cmd := exec.CommandContext(ctx, sysExe("schtasks.exe"), args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(buf.String())
		if detail != "" {
			return fmt.Errorf("create logon task: %w (%s)", err, detail)
		}
		return fmt.Errorf("create logon task: %w", err)
	}
	// Kick the keepalive now: the distro would otherwise idle-stop (and take
	// the service with it) before the next logon.
	if runNow {
		if err := exec.CommandContext(ctx, sysExe("schtasks.exe"), "/Run", "/TN", task).Run(); err != nil {
			i.printf("warn: could not start logon task %s: %v\n", task, err)
		}
	}
	return nil
}

// wslKeepaliveScript writes a hidden logon script. WSL's vmIdleTimeout stops
// the distro (and with it the resident service) after a minute without a
// session, so keep a background `sleep infinity` session alive.
func wslKeepaliveScript(opts Options) (string, error) {
	dir := WindowsStateDir()
	if dir == "" {
		return "", fmt.Errorf("LOCALAPPDATA is not set")
	}
	path := filepath.Join(dir, "wsl-keepalive.vbs")
	if opts.DryRun {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	distro := strings.ReplaceAll(opts.Distro, `"`, "")
	service := strings.ReplaceAll(opts.ServiceName, `"`, "")
	script := fmt.Sprintf(`Set sh = CreateObject("WScript.Shell")
sh.Run "wsl.exe -d %s -u root systemctl start %s", 0, True
sh.Run "wsl.exe -d %s -u root -e sleep infinity", 0, False
`, distro, service, distro)
	if err := os.WriteFile(path, []byte(script), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// selectAddr picks a Windows loopback port that the WSL localhost relay can
// bind. Hyper-V/WinNAT can put the default port (8790) in an excluded range,
// which fails with WSAEACCES even though the Linux daemon is healthy.
var selectAddr = func(requested string) (string, error) {
	return selectLoopbackAddr(requested, loopbackFallbackPorts)
}

// writeClientAPI records the selected URL for the desktop client and the UI
// installer. The client falls back to 8790 when the file is absent.
func writeClientAPI(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	url := "http://127.0.0.1:" + port
	p := WindowsStatePath("api-url.txt")
	if p == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(url+"\n"), 0o644)
}

// clientAPIURL returns the URL written by writeClientAPI (or the default).
func clientAPIURL() string {
	if p := WindowsStatePath("api-url.txt"); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			s := strings.TrimSpace(string(b))
			if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
				return s
			}
		}
	}
	return "http://localhost:8790"
}

func exposedAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "0.0.0.0:8790"
	}
	if host == "127.0.0.1" || host == "localhost" || host == "" {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, port)
}
