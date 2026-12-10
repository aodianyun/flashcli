//go:build linux

package setup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aodianyun/flashcli/go/internal/mirror"
)

// linuxBundleDir is a variable so tests can redirect extraction.
var linuxBundleDir = "/usr/local/share/flashcli"

// selectAddrLinux picks the service bind address; a variable so tests can pin
// it instead of probing real ports.
var selectAddrLinux = func(addr string) (string, error) {
	return selectLoopbackAddr(addr, loopbackFallbackPorts)
}

// groupNameRE is the subset of POSIX group names used by the Agent control
// file. It is validated before the name reaches a unit file or groupadd.
var groupNameRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// lookupGroup and createGroup are variables so tests never touch the host's
// real group database.
var (
	lookupGroup = user.LookupGroup
	createGroup = func(name string) error {
		return exec.Command("groupadd", "--system", name).Run()
	}
)

// ensureAgentGroup creates the group that owns the control endpoint file. The
// Agent refuses to start when --control-file-group names a missing group, so
// this must run before the unit is enabled.
func ensureAgentGroup(opts Options) error {
	group := strings.TrimSpace(opts.AgentControlFileGroup)
	if group == "" {
		return nil
	}
	if !groupNameRE.MatchString(group) {
		return fmt.Errorf("invalid --agent-control-file-group %q; use a lowercase POSIX group name", group)
	}
	if _, err := lookupGroup(group); err == nil {
		return nil
	}
	if opts.DryRun {
		return nil
	}
	if err := createGroup(group); err != nil {
		return fmt.Errorf("create group %q for the agent control file: %w", group, err)
	}
	return nil
}

// addInvokingUserToAgentGroup makes the sudo caller a member so the desktop can
// read the 0640 control file. Group membership only applies to new sessions;
// setup prints that a re-login is required.
func addInvokingUserToAgentGroup(opts Options) {
	group := strings.TrimSpace(opts.AgentControlFileGroup)
	userName := strings.TrimSpace(os.Getenv("SUDO_USER"))
	if group == "" || userName == "" || userName == "root" {
		return
	}
	if _, err := user.Lookup(userName); err != nil {
		return
	}
	_ = exec.Command("usermod", "-aG", group, userName).Run()
}

// resolveDistro is a no-op on Linux; WSL only exists on Windows.
func resolveDistro(_ context.Context, _ Env, opts Options) Options { return opts }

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

// installBundleSourceLinux installs the packaged flashcli-bundle wheel and
// points FLASHCLI_BUNDLE_PIP_SPEC at it, so bundle venvs do not need a git
// checkout of the repository. A source tarball from an older payload is still
// supported as a fallback.
func installBundleSourceLinux(opts Options, i installer) error {
	destDir := linuxBundleDir
	if wheel := bundleWheel(opts.BinDir); wheel != "" {
		if err := validateWheel(wheel); err != nil {
			return err
		}
		name := filepath.Base(wheel)
		target := filepath.Join(destDir, name)
		if !opts.DryRun {
			if err := os.MkdirAll(destDir, 0o755); err != nil {
				return err
			}
			blob, err := os.ReadFile(wheel)
			if err != nil {
				return err
			}
			// Write via a temporary file and rename so a crash can never leave a
			// truncated wheel at the path uv installs from.
			tmp := target + ".tmp"
			if err := os.WriteFile(tmp, blob, 0o644); err != nil {
				return err
			}
			if err := os.Rename(tmp, target); err != nil {
				_ = os.Remove(tmp)
				return err
			}
			// Older payloads extracted a source tree here; drop it so nothing
			// keeps using the in-place build path.
			_ = os.RemoveAll(filepath.Join(destDir, "flashcli-bundle"))
		}
		return writeBundleSpecLinux(opts, i, target+"[infer]", "bundled flashcli-bundle wheel")
	}
	src := filepath.Join(opts.BinDir, "flashcli-bundle.tar.gz")
	if _, err := os.Stat(src); err != nil {
		i.printf("warn: %s not found; bundle venvs fall back to FLASHCLI_INSTALL_REPO\n", src)
		return nil
	}
	if !opts.DryRun {
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return err
		}
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", src, err)
		}
		name := filepath.Clean(hdr.Name)
		if name == "." || filepath.IsAbs(name) || strings.HasPrefix(name, ".."+string(filepath.Separator)) || name == ".." {
			return fmt.Errorf("unsafe bundle path %q", hdr.Name)
		}
		target := filepath.Join(destDir, name)
		if opts.DryRun {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			if err := os.Chmod(target, mode); err != nil {
				return err
			}
		}
	}
	if opts.DryRun {
		return nil
	}

	return writeBundleSpecLinux(opts, i, destDir+"/flashcli-bundle[infer]", "bundled flashcli-bundle source")
}

// writeBundleSpecLinux writes FLASHCLI_BUNDLE_PIP_SPEC into install.env.
func writeBundleSpecLinux(opts Options, i installer, spec, label string) error {
	envFile := filepath.Join(opts.Home, "install.env")
	var lines []string
	if data, err := os.ReadFile(envFile); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "FLASHCLI_BUNDLE_PIP_SPEC=") {
				continue
			}
			lines = append(lines, line)
		}
	}
	// Do not accumulate blank lines across reinstalls.
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	lines = append(lines, "FLASHCLI_BUNDLE_PIP_SPEC="+spec)
	body := strings.Join(lines, "\n")
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if err := i.writeFile(envFile, []byte(body), 0o644, "bundle source"); err != nil {
		return err
	}
	i.printf("%s: %s\n", label, spec)
	return nil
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
	if err := i.copyBinary("flashcli", filepath.Join(binDir, "flashcli")); err != nil {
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
	cfg, err := json.MarshalIndent(map[string]any{
		"addr":         opts.Addr,
		"token":        opts.Token,
		"flashcli_bin": filepath.Join(binDir, "flashcli"),
		"public_host":  "127.0.0.1",
		"serve_host":   "127.0.0.1",
		"log_dir":      filepath.Join(opts.Home, "logs", "serve"),
		"max_loaded":   0,
	}, "", "  ")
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
	_ = os.WriteFile(autostartMarker, []byte("enabled\n"), 0o644)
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
