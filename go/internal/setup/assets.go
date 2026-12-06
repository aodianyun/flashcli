package setup

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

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

// CheckAssets verifies that the local payload satisfies the requested action.
// It is used by the installers (and tests) to fail before touching WSL/systemd.
func CheckAssets(env Env, opts Options, out io.Writer) error {
	opts = normalizeOptions(env, opts)
	names := assetNames(env, opts)
	if len(names) == 0 {
		fmt.Fprintln(out, "assets ok: none required")
		return nil
	}
	var missing []string
	for _, name := range names {
		if !assetMatch(opts.BinDir, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing local assets in %s: %s", opts.BinDir, strings.Join(missing, ", "))
	}
	fmt.Fprintf(out, "assets ok: %s\n", strings.Join(names, ", "))
	return nil
}

// assetAliases lists names the installer payload uses for the same binary. The
// Windows Inno script renames the agent/setup payload to short names.
func assetAliases(name string) []string {
	switch name {
	case "flashserver-agent-windows-amd64.exe":
		return []string{"flashserver-agent.exe"}
	case "flashserver-setup-windows-amd64.exe":
		return []string{"flashserver-setup.exe"}
	case "flashcli-linux-amd64":
		return []string{"flashcli"}
	case "flashserver-linux-amd64":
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

// releaseVersionFor resolves the release version whose assets are downloaded.
// An explicit target wins. An upgrade (or agent upgrade) without a target means
// "latest": otherwise the installed setup binary would only ever reinstall its
// own build. Installs default to the build version so a tagged installer is
// self-contained.
func releaseVersionFor(action, requested, buildVersion string) string {
	if v := strings.TrimSpace(requested); v != "" {
		return v
	}
	if action == "upgrade" || action == "upgrade-agent" {
		return "latest"
	}
	if buildVersion == "" || buildVersion == "dev" {
		return "latest"
	}
	return strings.TrimSpace(buildVersion)
}

type releaseSource struct {
	base string
	api  string
}

// releaseSources returns the download order. Domestic mirrors on: Gitee then
// upstream GitHub; off: GitHub then Gitee. A mirror that has not published a
// particular release must not block the install.
func releaseSources(mirrors bool) []releaseSource {
	if mirrors {
		return []releaseSource{
			{base: giteeReleaseBase, api: giteeReleaseAPI},
			{base: defaultReleaseBase, api: defaultReleaseAPI},
		}
	}
	return []releaseSource{
		{base: defaultReleaseBase, api: defaultReleaseAPI},
		{base: giteeReleaseBase, api: giteeReleaseAPI},
	}
}

func downloadAssets(ctx context.Context, opts *Options, names []string, dir string, out io.Writer) error {
	mirror.Apply()
	base := strings.TrimSpace(opts.ReleaseBase)
	explicit := base != ""
	if base == "" {
		base = strings.TrimSpace(os.Getenv("FLASHCLI_GO_RELEASE_BASE"))
		explicit = base != ""
	}
	api := strings.TrimSpace(opts.ReleaseAPI)
	if api == "" {
		api = strings.TrimSpace(os.Getenv("FLASHCLI_GO_RELEASE_API"))
	}
	explicit = explicit || api != ""

	var sources []releaseSource
	if explicit {
		// An explicit override must reach exactly that server, so do not add a
		// fallback that would silently download from a different host.
		defaults := releaseSources(mirror.Enabled())[0]
		if base == "" {
			base = defaults.base
		}
		if api == "" {
			api = defaults.api
		}
		sources = []releaseSource{{base: base, api: api}}
	} else {
		sources = releaseSources(mirror.Enabled())
	}

	ver := releaseVersionFor(opts.Action, opts.ReleaseVersion, version.Version)
	client := &http.Client{
		Timeout: 30 * time.Minute,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
		},
	}
	return downloadAssetsFrom(ctx, client, sources, ver, names, dir, out)
}

func downloadAssetsFrom(ctx context.Context, client *http.Client, sources []releaseSource, ver string, names []string, dir string, out io.Writer) error {
	var lastErr error
	for _, src := range sources {
		resolved := ver
		if resolved == "latest" {
			latest, err := selfupdate.LatestVersion(ctx, client, src.api)
			if err != nil {
				lastErr = fmt.Errorf("resolve latest release: %w (use --bin-dir or --release-version)", err)
				continue
			}
			resolved = latest
		}
		if err := downloadRelease(ctx, client, src.base, resolved, names, dir, out); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no release source available")
	}
	return lastErr
}

func downloadRelease(ctx context.Context, client *http.Client, base, ver string, names []string, dir string, out io.Writer) error {
	sumsURL := selfupdate.ReleaseURL(base, ver, checksumsAsset)
	sumsBlob, err := selfupdate.Download(ctx, client, sumsURL)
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
		data, err := selfupdate.Download(ctx, client, url)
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
