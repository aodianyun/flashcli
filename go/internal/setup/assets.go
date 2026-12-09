package setup

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The installer payload always travels with setup: the Linux/Windows packages
// and the flashserver-embed packages bundle the binaries next to it. Setup never
// downloads runtime assets from a release; upgrading means running the new
// package/installer.
func assetNames(env Env, opts Options) []string {
	arch := env.Arch
	exe := ""
	if env.OS == "windows" {
		exe = ".exe"
	}
	setup := "flashserver-setup-" + env.OS + "-" + arch + exe
	agent := "flashserver-agent-" + env.OS + "-" + arch + exe
	switch opts.Action {
	case "repair":
		return nil
	}
	names := []string{
		"flashcli-linux-" + arch,
		"flashserver-linux-" + arch,
	}
	if opts.Agent {
		names = append(names, agent)
	}
	// The running setup binary is used on Windows; Linux installs a sibling
	// flashserver-setup so the Agent can later repair the runtime.
	if env.OS == "linux" {
		names = append(names, setup)
	}
	return names
}

func assetsPresent(dir string, names []string) bool {
	for _, name := range names {
		if !assetMatch(dir, name) {
			return false
		}
	}
	return true
}

func assetMatch(dir, name string) bool {
	for _, candidate := range append([]string{name, assetShortName(name)}, assetAliases(name)...) {
		if fileExists(filepath.Join(dir, candidate)) {
			return true
		}
	}
	return false
}

func missingAssets(dir string, names []string) []string {
	var missing []string
	for _, name := range names {
		if !assetMatch(dir, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// CheckAssets verifies that the local payload satisfies the requested action.
// It is used by the installers (and tests) to fail before touching WSL/systemd.
func CheckAssets(env Env, opts Options, out io.Writer) error {
	opts = normalizeOptions(env, opts)
	names := assetNames(env, opts)
	if len(names) == 0 {
		fmt.Fprintln(out, "assets ok: none required")
		return nil
	}
	if missing := missingAssets(opts.BinDir, names); len(missing) > 0 {
		return fmt.Errorf("missing local assets in %s: %s", opts.BinDir, strings.Join(missing, ", "))
	}
	fmt.Fprintf(out, "assets ok: %s\n", strings.Join(names, ", "))
	return nil
}

// requireLocalAssets fails an install before touching the host when the payload
// is incomplete. Bundled installers and flashserver-embed packages include every
// required binary; a standalone setup copy must pass --bin-dir.
func requireLocalAssets(env Env, opts Options) error {
	names := assetNames(env, opts)
	if missing := missingAssets(opts.BinDir, names); len(missing) > 0 {
		return fmt.Errorf(
			"missing local assets in %s: %s (install from the platform package or the flashserver-embed archive, or pass --bin-dir)",
			opts.BinDir, strings.Join(missing, ", "))
	}
	return nil
}

// assetAliases lists names the installer payload uses for the same binary. The
// Windows Inno script renames the setup/agent payload to short names, and the
// Linux payload keeps its real name, so match by prefix to stay
// architecture-agnostic: an arm64 payload renames the pair the same way.
func assetAliases(name string) []string {
	switch {
	case strings.HasPrefix(name, "flashserver-agent"):
		return []string{"flashserver-agent.exe"}
	case strings.HasPrefix(name, "flashserver-setup"):
		return []string{"flashserver-setup.exe"}
	case strings.HasPrefix(name, "flashcli-linux-"):
		return []string{"flashcli"}
	case strings.HasPrefix(name, "flashserver-linux-"):
		return []string{"flashserver"}
	default:
		return nil
	}
}

func assetShortName(name string) string {
	switch {
	case strings.HasPrefix(name, "flashserver-agent"):
		return "flashserver-agent"
	case strings.HasPrefix(name, "flashserver-setup"):
		return "flashserver-setup"
	case strings.HasPrefix(name, "flashserver"):
		return "flashserver"
	default:
		return "flashcli"
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
