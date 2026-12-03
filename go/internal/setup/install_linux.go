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
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/aodianyun/flashcli/go/internal/mirror"
)

// linuxBundleDir is a variable so tests can redirect extraction.
var linuxBundleDir = "/usr/local/share/flashcli"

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
	// Avoid walking a large model cache on every repair/upgrade. The first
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

// installBundleSourceLinux extracts the packaged flashcli-bundle source and
// points FLASHCLI_BUNDLE_PIP_SPEC at it, so bundle venvs do not need a git
// checkout of the repository.
func installBundleSourceLinux(opts Options, i installer) error {
	src := filepath.Join(opts.BinDir, "flashcli-bundle.tar.gz")
	if _, err := os.Stat(src); err != nil {
		i.printf("warn: %s not found; bundle venvs fall back to FLASHCLI_INSTALL_REPO\n", src)
		return nil
	}
	destDir := linuxBundleDir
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

	spec := destDir + "/flashcli-bundle[infer]"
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
	lines = append(lines, "FLASHCLI_BUNDLE_PIP_SPEC="+spec)
	body := strings.Join(lines, "\n")
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if err := i.writeFile(envFile, []byte(body), 0o644, "bundle source"); err != nil {
		return err
	}
	i.printf("bundled flashcli-bundle source: %s\n", spec)
	return nil
}

// upgradeAgent replaces only the control agent binary/unit and restarts it.
// The runtime service and its data are left untouched.
func upgradeAgent(ctx context.Context, env Env, opts Options, out io.Writer) error {
	i := installer{env: env, opts: opts, out: out}
	if !opts.DryRun && geteuid() != 0 {
		return fmt.Errorf("agent upgrade requires root; rerun with sudo")
	}
	binDir := filepath.Join(opts.Prefix, "bin")
	if err := i.installSetupBinary(filepath.Join(binDir, "flashserver-setup")); err != nil {
		return err
	}
	if err := i.copyBinary("flashserver-agent", filepath.Join(binDir, "flashserver-agent")); err != nil {
		return err
	}
	if opts.NoService {
		i.printf("agent binary upgraded; service install skipped\n")
		return nil
	}
	unit := agentSystemdUnit(opts, binDir)
	if err := i.writeFile(filepath.Join(systemdUnitDir, opts.AgentServiceName+".service"), []byte(unit), 0o644, "agent systemd service"); err != nil {
		return err
	}
	if err := i.run(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := i.run(ctx, "systemctl", "enable", opts.AgentServiceName); err != nil {
		return err
	}
	return i.run(ctx, "systemctl", "restart", opts.AgentServiceName)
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
				filepath.Join(binDir, "flashserver-agent"), opts.AgentControlFile, opts.ServiceName, opts.AgentAPIURL)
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
	if err := i.run(ctx, "systemctl", "restart", opts.ServiceName); err != nil {
		return err
	}
	if opts.Agent {
		if err := i.run(ctx, "systemctl", "enable", opts.AgentServiceName); err != nil {
			return err
		}
		if err := i.run(ctx, "systemctl", "restart", opts.AgentServiceName); err != nil {
			return err
		}
	}
	_ = os.WriteFile(autostartMarker, []byte("enabled\n"), 0o644)
	if opts.DryRun {
		return nil
	}
	emitPhase(out, "checking_health", 95, "waiting for /health")
	return waitHealth(ctx, opts.Addr, opts.Token)
}
