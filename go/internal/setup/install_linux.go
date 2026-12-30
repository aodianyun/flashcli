//go:build linux

package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aodianyun/flashcli/go/internal/autostart"
	"github.com/aodianyun/flashcli/go/internal/device"
	"github.com/aodianyun/flashcli/go/internal/mirror"
)

// selectAddrLinux picks the service bind address; a variable so tests can pin
// it instead of probing real ports.
var selectAddrLinux = func(addr string) (string, error) {
	return selectLoopbackAddr(addr, loopbackFallbackPorts)
}

// systemdAvailable reports whether systemd is actually the service manager.
// Containers often have systemctl installed but no /run/systemd/system; the
// package must not pretend it can enable a unit there. It is a variable so
// tests can exercise both the service and no-service branches.
var systemdAvailable = func() bool {
	info, err := os.Stat("/run/systemd/system")
	return err == nil && info.IsDir()
}

// chownHome gives the service user ownership of its shared state. Setup runs
// as root, but config/mirror/install.env and the log tree must be writable by
// the unprivileged service account (a manual `sudo flashserver-setup` uses the
// invoking user, packages use the `flashserver` account).
func lookupUserIDs(username string) (int, int, error) {
	u, err := user.Lookup(username)
	if err != nil {
		return 0, 0, fmt.Errorf("lookup service user %q: %w", username, err)
	}
	uid, uerr := strconv.Atoi(u.Uid)
	gid, gerr := strconv.Atoi(u.Gid)
	if uerr != nil || gerr != nil {
		return 0, 0, fmt.Errorf("invalid uid/gid for %q", username)
	}
	return uid, gid, nil
}

func chownDeviceIdentity(path, username string) error {
	if path == "" || username == "" || username == "root" {
		return nil
	}
	uid, gid, err := lookupUserIDs(username)
	if err != nil {
		return err
	}
	for _, target := range []string{filepath.Dir(path), path} {
		if err := os.Chown(target, uid, gid); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("chown %s to %s: %w", target, username, err)
		}
	}
	return nil
}

// ensureDeviceIdentityOwnership repairs ownership left behind by a partially
// applied refresh without rewriting the store contents.
func ensureDeviceIdentityOwnership(path, username string) error {
	if path == "" || username == "" || username == "root" {
		return nil
	}
	uid, gid, err := lookupUserIDs(username)
	if err != nil {
		return err
	}
	mismatch := false
	for _, target := range []string{filepath.Dir(path), path} {
		info, err := os.Stat(target)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("stat %s: %w", target, err)
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && (int(st.Uid) != uid || int(st.Gid) != gid) {
			mismatch = true
			break
		}
	}
	if !mismatch {
		return nil
	}
	return chownDeviceIdentity(path, username)
}

func chownHome(home, username string) error {
	if home == "" || username == "" || username == "root" {
		return nil
	}
	uid, gid, err := lookupUserIDs(username)
	if err != nil {
		return err
	}
	// Avoid walking a large model cache on every repair/reinstall. The first
	// install runs as root and leaves the home root-owned; later runs see the
	// service user and skip the recursive chown.
	if info, err := os.Stat(home); err == nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) == uid && int(st.Gid) == gid {
			return nil
		}
	}
	return filepath.Walk(home, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := os.Chown(path, uid, gid); err != nil {
			return err
		}
		return nil
	})
}

func installLinux(ctx context.Context, env Env, opts Options, out io.Writer) error {
	i := installer{env: env, opts: opts, out: out}
	if !opts.DryRun && geteuid() != 0 {
		return fmt.Errorf("native installation requires root; rerun with sudo")
	}
	emitPhase(out, "installing", 20, "installing binaries")
	binDir := filepath.Join(opts.Prefix, "bin")
	if err := i.installSetupBinary(filepath.Join(binDir, "flashserver-setup")); err != nil {
		return err
	}
	if err := i.copyBinary("flashserver", filepath.Join(binDir, "flashserver")); err != nil {
		return err
	}
	if opts.Agent {
		if err := i.copyBinary("flashserver-agent", filepath.Join(binDir, "flashserver-agent")); err != nil {
			return err
		}
		if err := ensureAgentGroup(opts); err != nil {
			return err
		}
		if !opts.DryRun {
			addInvokingUserToAgentGroup(opts)
		}
		i.printf("agent control file %s (mode %s, group %s)\n",
			opts.AgentControlFile, opts.AgentControlFileMode, opts.AgentControlFileGroup)
		if opts.AgentControlFileGroup != "" {
			i.printf("note: users in group %s can control the runtime; log in again after a group change\n",
				opts.AgentControlFileGroup)
		}
	}
	// Capture the exact id held by a running old daemon before stopping it;
	// environment changes must not rotate an existing identity during an
	// upgrade.
	oldID := ""
	if !opts.DryRun {
		oldID = queryRunningDeviceID(ctx, opts.ConfigPath, opts.Addr, opts.Token)
		storePath := device.StorePathInHome(opts.Home)
		if _, err := device.EnsureIdentity(ctx, device.EnsureOptions{
			Path:            storePath,
			EnvID:           os.Getenv("FLASHCLI_DEVICE_ID"),
			Facts:           deviceHostFacts(ctx),
			PreferredID:     oldID,
			PreferredSource: device.OriginMigratedOldDaemon,
		}); err != nil {
			return fmt.Errorf("initialize device identity: %w", err)
		}
		if err := chownDeviceIdentity(storePath, opts.User); err != nil {
			return err
		}
	}
	// On upgrade the previously installed prerm may not have stopped the old
	// unit (dpkg runs the old scripts), so stop it here before probing.
	if !opts.DryRun {
		_ = i.run(ctx, "systemctl", "stop", opts.ServiceName)
		if opts.Agent {
			_ = i.run(ctx, "systemctl", "stop", opts.AgentServiceName)
		}
	}
	// Pick a free loopback port so a busy 8790 (another flashserver, a WSL
	// mirror, or a reserved range) does not leave the service in a restart loop.
	// On upgrade, start from the port recorded in the existing config so the
	// address does not creep upward on every reinstall.
	if !opts.DryRun {
		requested := opts.Addr
		if data, err := os.ReadFile(opts.ConfigPath); err == nil {
			var prev struct {
				Addr string `json:"addr"`
			}
			if json.Unmarshal(data, &prev) == nil {
				if addr := strings.TrimSpace(prev.Addr); addr != "" && (opts.Addr == "" || opts.Addr == "127.0.0.1:8790") {
					requested = addr
				}
			}
		}
		addr, err := selectAddrLinux(requested)
		if err != nil {
			return err
		}
		if addr != requested {
			i.printf("API address %s is unavailable; using %s\n", requested, addr)
		}
		opts.Addr = addr
	}
	licenseCode := resolveLicenseCode(opts.LicenseCode, readConfigLicenseCode(opts.ConfigPath))
	config := map[string]any{
		"addr":        opts.Addr,
		"token":       opts.Token,
		"public_host": "127.0.0.1",
		"serve_host":  "127.0.0.1",
		"log_dir":     filepath.Join(opts.Home, "logs", "serve"),
		"max_loaded":  0,
	}
	setLicenseCode(config, licenseCode)
	cfg, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	emitPhase(out, "installing", 50, "writing configuration")
	if err := i.writeFile(opts.ConfigPath, append(cfg, '\n'), 0o600, "flashserver config"); err != nil {
		return err
	}
	// Discovery file for clients (the desktop cannot read the root-only config).
	if err := i.writeFile(apiURLPath(opts), []byte("http://"+opts.Addr+"\n"), 0o644, "api url"); err != nil {
		return err
	}
	if err := i.writeFile(filepath.Join(opts.Home, mirror.EnvFile), mirrorEnvContent(), 0o644, "domestic mirrors"); err != nil {
		return err
	}
	if err := installBundleSourceLinux(opts, i); err != nil {
		return err
	}
	if !opts.DryRun && opts.User != "" && opts.User != "root" {
		uid, gid, err := lookupUserIDs(opts.User)
		if err != nil {
			return err
		}
		_ = os.Chown(opts.ConfigPath, uid, gid)
		if err := chownHome(opts.Home, opts.User); err != nil {
			return fmt.Errorf("chown %s to %s: %w", opts.Home, opts.User, err)
		}
	}
	if opts.NoService || !systemdAvailable() {
		i.printf("service install skipped; start manually:\n")
		i.printf("  FLASHCLI_HOME=%s %s --config %s\n", opts.Home, filepath.Join(binDir, "flashserver"), opts.ConfigPath)
		if opts.Agent {
			i.printf("  %s --listen 127.0.0.1:0 --control-file %s --service %s --api-url %s\n",
				filepath.Join(binDir, "flashserver-agent"), opts.AgentControlFile, opts.ServiceName, agentHealthURL(opts))
		}
		if !opts.NoService {
			i.printf("\n")
			i.printf("============================================================\n")
			i.printf("  IMPORTANT: systemd is NOT available on this host.\n")
			i.printf("  flashcli was installed WITHOUT a service and will NOT start at boot.\n")
			i.printf("  Use a systemd VM/WSL for automatic startup, or start manually\n")
			i.printf("  with the commands above.\n")
			i.printf("============================================================\n\n")
		}
		return nil
	}
	unit := systemdUnit(opts, binDir)
	if err := i.writeFile(filepath.Join(systemdUnitDir, opts.ServiceName+".service"), []byte(unit), 0o644, "systemd service"); err != nil {
		return err
	}
	if opts.Agent {
		agentUnit := agentSystemdUnit(opts, binDir)
		if err := i.writeFile(filepath.Join(systemdUnitDir, opts.AgentServiceName+".service"), []byte(agentUnit), 0o644, "agent systemd service"); err != nil {
			return err
		}
	}
	emitPhase(out, "starting", 80, "enabling the service")
	if err := i.run(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := i.run(ctx, "systemctl", "enable", opts.ServiceName); err != nil {
		return err
	}
	// A unit that hit its start limit (Restart=always + StartLimitBurst) refuses
	// to start until the failure state is cleared; an upgrade must not leave the
	// service stuck in that state.
	_ = i.run(ctx, "systemctl", "reset-failed", opts.ServiceName)
	if err := i.run(ctx, "systemctl", "restart", opts.ServiceName); err != nil {
		return err
	}
	if opts.Agent {
		if err := i.run(ctx, "systemctl", "enable", opts.AgentServiceName); err != nil {
			return err
		}
		_ = i.run(ctx, "systemctl", "reset-failed", opts.AgentServiceName)
		if err := i.run(ctx, "systemctl", "restart", opts.AgentServiceName); err != nil {
			return err
		}
	}
	_ = autostart.WriteEnabled(autostartMarker, true)
	if opts.DryRun {
		return nil
	}
	emitPhase(out, "checking_health", 95, "waiting for /health")
	if err := waitHealth(ctx, opts.Addr, opts.Token); err != nil {
		if tail := serviceLogTail(opts.ServiceName, 12); tail != "" {
			return fmt.Errorf("%w\nservice log (systemctl status %s / journalctl -u %s):\n%s", err, opts.ServiceName, opts.ServiceName, tail)
		}
		return err
	}
	return nil
}

func refreshLinuxDeviceID(ctx context.Context, env Env, opts Options, out io.Writer) error {
	if geteuid() != 0 {
		return fmt.Errorf("device identity refresh requires root; rerun with sudo")
	}
	// Prefer the service home recorded by the installed config so the refresh
	// command finds the same store even when --home was supplied at install time.
	home := strings.TrimSpace(opts.Home)
	if data, err := os.ReadFile(opts.ConfigPath); err == nil {
		if configured := configServerHome(data); configured != "" && strings.HasPrefix(configured, "/") {
			home = configured
		}
	}
	storePath := device.StorePathInHome(home)
	facts := deviceHostFacts(ctx)
	if opts.PreviewDeviceID {
		return previewDeviceIDRefresh(storePath, facts, out)
	}
	previous, existed, err := device.ReadStore(storePath)
	if err != nil {
		return fmt.Errorf("read device identity: %w", err)
	}
	_, changed, err := device.RefreshIdentity(ctx, storePath, facts)
	if err != nil {
		return fmt.Errorf("refresh device identity: %w", err)
	}
	if !changed {
		// Repair ownership left by an earlier partial apply before skipping.
		if err := ensureDeviceIdentityOwnership(storePath, opts.User); err != nil {
			return err
		}
		fmt.Fprintln(out, "Device identity unchanged; refresh skipped.")
		printDeviceIDRefreshResult(out, false)
		return nil
	}
	if err := chownDeviceIdentity(storePath, opts.User); err != nil {
		if rollbackErr := rollbackDeviceIdentity(ctx, storePath, previous, existed); rollbackErr != nil {
			return fmt.Errorf("%w (rollback device identity: %v)", err, rollbackErr)
		}
		return err
	}
	removeAliasCacheFile(home)
	if opts.AgentManaged {
		// The Agent restarts the systemd unit after setup returns.
		printDeviceIDRefreshResult(out, true)
		fmt.Fprintln(out, "Device identity refreshed; flashserver restart deferred to Agent.")
		return nil
	}
	i := installer{env: env, opts: opts, out: out}
	if err := i.run(ctx, "systemctl", "restart", opts.ServiceName); err != nil {
		if rollbackErr := rollbackDeviceIdentity(ctx, storePath, previous, existed); rollbackErr != nil {
			return fmt.Errorf("restart flashserver: %w (rollback device identity: %v)", err, rollbackErr)
		}
		return fmt.Errorf("restart flashserver: %w", err)
	}
	printDeviceIDRefreshResult(out, true)
	fmt.Fprintln(out, "Device identity refreshed; flashserver restarted.")
	return nil
}

// apiURLPath is the world-readable discovery file clients use to find the
// service port (the config itself is 0600).
func apiURLPath(opts Options) string {
	return filepath.Join(filepath.Dir(opts.ConfigPath), "api-url")
}

// serviceLogTail returns the last lines of a systemd unit, best effort.
func serviceLogTail(unit string, lines int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "journalctl", "-u", unit, "-n", strconv.Itoa(lines), "--no-pager", "-o", "cat")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
