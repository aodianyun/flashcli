package setup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/selfupdate"
	"github.com/aodianyun/flashcli/go/internal/version"
)

const (
	defaultReleaseBase = "https://github.com/aodianyun/flashcli/releases/download"
	defaultReleaseAPI  = "https://api.github.com/repos/aodianyun/flashcli/releases/latest"
	giteeReleaseBase   = "https://gitee.com/aodiansoft/flashcli/releases/download"
	giteeReleaseAPI    = "https://gitee.com/api/v5/repos/aodiansoft/flashcli/releases/latest"
	checksumsAsset     = "sha256sums.txt"
)

// ensureAssetBinaries uses local release assets when present, otherwise
// downloads flashcli/flashserver from the release matching this setup build.
// The returned cleanup func removes a temporary download directory.
func ensureAssetBinaries(ctx context.Context, env Env, opts *Options, out io.Writer) (func(), error) {
	names := assetNames(env, *opts)
	if len(names) == 0 {
		return func() {}, nil
	}
	// An explicit upgrade must fetch the target release even when the setup
	// payload still contains the old binaries.
	if opts.Action != "upgrade" && opts.Action != "upgrade-agent" && assetsPresent(opts.BinDir, names) {
		return func() {}, nil
	}

	tmp, err := os.MkdirTemp("", "flashserver-setup-assets-*")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }
	if err := downloadAssets(ctx, opts, names, tmp, out); err != nil {
		cleanup()
		return nil, err
	}
	opts.BinDir = tmp
	return cleanup, nil
}

// assetNames lists the release assets the requested action needs. Runtime
// binaries are always Linux (Windows runs them in WSL); setup/agent assets use
// the host OS.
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
	case "upgrade-agent":
		return []string{agent, setup}
	}
	names := []string{
		"flashcli-linux-" + arch,
		"flashserver-linux-" + arch,
	}
	if opts.Agent {
		names = append(names, agent)
	}
	// The running setup binary is used on Windows; Linux installs a sibling
	// flashserver-setup so the Agent can later orchestrate upgrades.
	if env.OS == "linux" {
		names = append(names, setup)
	}
	return names
}

func assetsPresent(dir string, names []string) bool {
	for _, name := range names {
		short := assetShortName(name)
		if fileExists(filepath.Join(dir, name)) || fileExists(filepath.Join(dir, short)) {
			continue
		}
		return false
	}
	return true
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

func downloadAssets(ctx context.Context, opts *Options, names []string, dir string, out io.Writer) error {
	mirror.Apply()
	base := strings.TrimSpace(opts.ReleaseBase)
	if base == "" {
		base = strings.TrimSpace(os.Getenv("FLASHCLI_GO_RELEASE_BASE"))
	}
	api := strings.TrimSpace(opts.ReleaseAPI)
	if api == "" {
		api = strings.TrimSpace(os.Getenv("FLASHCLI_GO_RELEASE_API"))
	}
	if base == "" || api == "" {
		if mirror.Enabled() {
			if base == "" {
				base = giteeReleaseBase
			}
			if api == "" {
				api = giteeReleaseAPI
			}
		} else {
			if base == "" {
				base = defaultReleaseBase
			}
			if api == "" {
				api = defaultReleaseAPI
			}
		}
	}
	ver := strings.TrimSpace(opts.ReleaseVersion)
	if ver == "" {
		if version.Version == "" || version.Version == "dev" {
			ver = "latest"
		} else {
			ver = version.Version
		}
	}
	if ver == "latest" {
		latest, err := selfupdate.LatestVersion(ctx, nil, api)
		if err != nil {
			return fmt.Errorf("resolve latest release: %w (use --bin-dir or --release-version)", err)
		}
		ver = latest
	}
	sumsURL := selfupdate.ReleaseURL(base, ver, checksumsAsset)
	sumsBlob, err := selfupdate.Download(ctx, nil, sumsURL)
	if err != nil {
		return fmt.Errorf("download %s: %w (use --bin-dir or --release-version)", sumsURL, err)
	}
	sums := selfupdate.ParseChecksums(string(sumsBlob))
	for _, baseName := range names {
		name := baseName
		url := selfupdate.ReleaseURL(base, ver, name)
		if _, err := fmt.Fprintf(out, "download %s\n", url); err != nil {
			return err
		}
		data, err := selfupdate.Download(ctx, nil, url)
		if err != nil {
			return fmt.Errorf("download %s: %w", url, err)
		}
		want := sums[name]
		if want == "" {
			return fmt.Errorf("%s not found in %s", name, sumsURL)
		}
		if err := selfupdate.Verify(data, want); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, baseName), data, 0o755); err != nil {
			return err
		}
	}
	return nil
}
