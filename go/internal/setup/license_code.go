package setup

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"strings"
)

// configLicenseCode extracts the optional FlashHub license code from an
// existing flashserver config. Invalid JSON yields no code so a repair can
// still proceed; the daemon reports the real parse error itself.
func configLicenseCode(data []byte) string {
	var prev struct {
		LicenseCode string `json:"license_code"`
	}
	if err := json.Unmarshal(data, &prev); err != nil {
		return ""
	}
	return strings.TrimSpace(prev.LicenseCode)
}

func readConfigLicenseCode(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return configLicenseCode(data)
}

// resolveLicenseCode prefers an explicit setup value and otherwise preserves
// the code already stored in the config, so repair/upgrade does not silently
// unbind a licensed device.
func resolveLicenseCode(explicit, previous string) string {
	if code := strings.TrimSpace(explicit); code != "" {
		return code
	}
	return strings.TrimSpace(previous)
}

func setLicenseCode(config map[string]any, code string) {
	if code = strings.TrimSpace(code); code != "" {
		config["license_code"] = code
	}
}

// readWSLConfigLicenseCode reads the existing config inside the WSL distro
// before setup rewrites it. A missing file (first install) is not an error.
func readWSLConfigLicenseCode(ctx context.Context, opts Options) string {
	if opts.DryRun || strings.TrimSpace(opts.ConfigPath) == "" {
		return ""
	}
	cmd := exec.CommandContext(ctx, sysExe("wsl.exe"), "-d", opts.Distro, "-u", "root", "--", "cat", opts.ConfigPath)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return configLicenseCode(out)
}

const defaultWSLServerHome = "/var/lib/flashserver/.flashcli"

// readWSLServerHome derives the runtime home of an existing WSL install from
// its config's log_dir. Empty means there is no previous install to inherit.
func readWSLServerHome(ctx context.Context, opts Options) string {
	if opts.DryRun || strings.TrimSpace(opts.ConfigPath) == "" {
		return ""
	}
	cmd := exec.CommandContext(ctx, sysExe("wsl.exe"), "-d", opts.Distro, "-u", "root", "--", "cat", opts.ConfigPath)
	out, err := cmd.Output()
	if err == nil {
		if home := configServerHome(out); home != "" {
			return home
		}
	}
	// An uninstall without purge removes the config while keeping the legacy
	// data home; a reinstall must keep using those cached models/runtimes.
	probe := exec.CommandContext(ctx, sysExe("wsl.exe"), "-d", opts.Distro, "-u", "root", "--",
		"sh", "-c", "if [ -d /root/.flashcli ]; then printf /root/.flashcli; fi")
	if legacy, perr := probe.Output(); perr == nil && strings.TrimSpace(string(legacy)) == "/root/.flashcli" {
		return "/root/.flashcli"
	}
	return ""
}

func configServerHome(data []byte) string {
	var prev struct {
		LogDir string `json:"log_dir"`
	}
	if json.Unmarshal(data, &prev) != nil {
		return ""
	}
	logDir := path.Clean(strings.TrimSpace(prev.LogDir))
	if path.Base(logDir) != "serve" || path.Base(path.Dir(logDir)) != "logs" {
		return ""
	}
	home := path.Dir(path.Dir(logDir))
	if home == "/" || home == "." {
		return ""
	}
	return home
}

// safeWSLDataPath rejects config-derived homes that would make purge target a
// shared or system directory instead of a dedicated flashserver data root.
func safeWSLDataPath(home string) bool {
	home = strings.TrimSpace(home)
	if home == "" || !strings.HasPrefix(home, "/") {
		return false
	}
	clean := path.Clean(home)
	switch clean {
	case "/", "/bin", "/boot", "/dev", "/etc", "/home", "/lib", "/lib64",
		"/opt", "/proc", "/root", "/run", "/sbin", "/srv", "/sys", "/tmp",
		"/usr", "/usr/bin", "/usr/lib", "/usr/local", "/usr/local/bin",
		"/usr/sbin", "/var", "/var/lib", "/var/tmp":
		return false
	}
	return true
}
