// Package pythonprovision resolves (and optionally installs) the interpreter a
// bundle needs: env override -> provisioned standalone -> system python ->
// auto-install from a Gitee or GitHub python-build-standalone release.
package pythonprovision

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/errs"
	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/progress"
)

// DefaultStandaloneTag mirrors standalone_release.DEFAULT_STANDALONE_TAG.
var DefaultStandaloneTag = "20260602"

// DefaultGiteeMirrorBase is the dedicated Gitee tools repository. The %s is
// the python-build-standalone tag. Gitee's 100 MiB attachment limit is why the
// mirror publishes install_only_stripped assets (see scripts/mirror_python_standalone.sh).
const DefaultGiteeMirrorBase = "https://gitee.com/aodiansoft/flashcli-tools/releases/download/tools-python-standalone-v%s"

const manifestName = "python-standalone.json"

// HTTPClient is used for tarball downloads; replaceable in tests.
var HTTPClient = http.DefaultClient

var envLoaded bool

// Root is the user-writable prefix for standalone Python.
func Root() string {
	if v := strings.TrimSpace(os.Getenv("FLASHCLI_PYTHON_ROOT")); v != "" {
		return expandHome(v)
	}
	return filepath.Join(paths.Home(), "python")
}

// EnvFile is the generated python-runtime.env path.
func EnvFile() string {
	if v := strings.TrimSpace(os.Getenv("FLASHCLI_PYTHON_ENV")); v != "" {
		return expandHome(v)
	}
	return filepath.Join(paths.Home(), "python-runtime.env")
}

// LoadEnvFile loads FLASHCLI_PY*_BIN from EnvFile without overriding the env.
func LoadEnvFile() {
	if envLoaded {
		return
	}
	envLoaded = true
	blob, err := os.ReadFile(EnvFile())
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(blob), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.Trim(strings.TrimSpace(line[eq+1:]), `"'`)
		if strings.HasPrefix(key, "FLASHCLI_PY") && strings.HasSuffix(key, "_BIN") && val != "" {
			if _, exists := os.LookupEnv(key); !exists {
				os.Setenv(key, val)
			}
		}
	}
}

// Enabled reports whether auto-install is allowed.
func Enabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FLASHCLI_AUTO_INSTALL_BUNDLE_PYTHON"))) {
	case "0", "false", "no", "off":
		return false
	}
	return true
}

// Triplet returns the python-build-standalone target triple.
func Triplet() (string, error) {
	machine := strings.ToLower(strings.TrimSpace(os.Getenv("FLASHCLI_TEST_MACHINE")))
	if machine == "" {
		machine = runtime.GOARCH
	}
	return tripletFor(runtime.GOOS, machine)
}

func tripletFor(goos, machine string) (string, error) {
	arch := ""
	switch strings.ToLower(strings.TrimSpace(machine)) {
	case "amd64", "x86_64":
		arch = "x86_64"
	case "arm64", "aarch64":
		arch = "aarch64"
	}
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "linux":
		if arch != "" {
			return arch + "-unknown-linux-gnu", nil
		}
	case "windows":
		if arch != "" {
			return arch + "-pc-windows-msvc", nil
		}
	}
	return "", fmt.Errorf("Standalone Python install is not supported on this platform (%s/%s)", goos, machine)
}

func mm(abi string) string { return abi[0:1] + "." + abi[1:] }

// Resolve returns an interpreter path for abi ("312"), or ("", false).
func Resolve(abi string) (string, bool) {
	LoadEnvFile()
	if v := strings.TrimSpace(os.Getenv("FLASHCLI_PY" + abi + "_BIN")); v != "" {
		if reportsMinor(v, abi) {
			return v, true
		}
		return "", false
	}
	root := filepath.Join(Root(), mm(abi))
	var provisionedCandidates []string
	if runtime.GOOS == "windows" {
		provisionedCandidates = []string{
			filepath.Join(root, "python.exe"),
			filepath.Join(root, "Scripts", "python.exe"),
		}
	} else {
		binDir := filepath.Join(root, "bin")
		for _, name := range []string{"python" + mm(abi), "python3", "python"} {
			provisionedCandidates = append(provisionedCandidates, filepath.Join(binDir, name))
		}
	}
	for _, candidate := range provisionedCandidates {
		if isExecutable(candidate) && reportsMinor(candidate, abi) {
			return candidate, true
		}
	}
	for _, p := range systemPythonCandidates(abi) {
		if reportsMinor(p, abi) {
			return p, true
		}
	}
	return "", false
}

// systemPythonCandidates returns PATH/launcher interpreters to version-check.
func systemPythonCandidates(abi string) []string {
	var names []string
	if runtime.GOOS == "windows" {
		names = []string{"python", "python3", "python" + mm(abi), "python" + abi[1:]}
	} else {
		names = []string{"python" + mm(abi), "python3." + abi[1:]}
	}
	var out []string
	if runtime.GOOS == "windows" {
		// Prefer the py launcher over the Store alias that bare `python` may
		// resolve to on a clean Windows machine.
		if p := pyLauncherPython(abi); p != "" {
			out = append(out, p)
		}
	}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// pyLauncherPython resolves the Windows `py -3.X` launcher to its real exe.
func pyLauncherPython(abi string) string {
	py, err := exec.LookPath("py")
	if err != nil {
		return ""
	}
	out, err := exec.Command(py, "-"+mm(abi), "-c", "import sys; print(sys.executable)").Output()
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(out))
	if p == "" || !reportsMinor(p, abi) {
		return ""
	}
	return p
}

// UsablePython reports whether path launches a Python 3.9+ interpreter.
// Windows Store shims (which exit with an error code instead of running
// Python) and missing/broken paths return false.
func UsablePython(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-c", "import sys; raise SystemExit(0 if sys.version_info >= (3, 9) else 1)")
	return cmd.Run() == nil
}

// FindAnyPython returns the first usable Python 3.9+ interpreter among the
// supplied environment variable names, the Windows py launcher (resolved to
// its real executable), and PATH candidates. Non-working shims such as the
// Windows Store alias are rejected.
func FindAnyPython(envNames ...string) (string, bool) {
	seen := map[string]bool{}
	try := func(path string) (string, bool) {
		path = strings.TrimSpace(path)
		if path == "" {
			return "", false
		}
		key := path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(path)
		}
		if seen[key] {
			return "", false
		}
		seen[key] = true
		if !UsablePython(path) {
			return "", false
		}
		return path, true
	}
	for _, name := range envNames {
		if name == "" {
			continue
		}
		if path, ok := try(os.Getenv(name)); ok {
			return path, true
		}
	}
	if path, ok := try(platformLauncherPython()); ok {
		return path, true
	}
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil {
			if resolved, ok := try(path); ok {
				return resolved, true
			}
		}
	}
	return "", false
}

// Ensure resolves or (when allowed) installs the interpreter.
func Ensure(ctx context.Context, abi string, autoInstall, quiet bool) (string, bool, error) {
	if p, ok := Resolve(abi); ok {
		return p, true, nil
	}
	if !autoInstall || !Enabled() {
		return "", false, nil
	}
	p, err := InstallStandalone(ctx, abi, quiet)
	if err != nil {
		return "", false, err
	}
	return p, true, nil
}

var versionInfoRe = regexp.MustCompile(`\((\d+),\s*(\d+)\)`)

func reportsMinor(pyBin, abi string) bool {
	out, err := exec.Command(pyBin, "-c", "import sys; print(sys.version_info[:2])").Output()
	if err != nil {
		return false
	}
	m := versionInfoRe.FindStringSubmatch(string(out))
	if m == nil {
		return false
	}
	return m[1] == abi[0:1] && m[2] == abi[1:]
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

// Asset is a resolved standalone tarball.
type Asset struct {
	PyMinor  string
	Triplet  string
	Tag      string
	Filename string
	URL      string
	MD5      string
	SHA256   string
	Size     int64
}

type manifestFile struct {
	PyMinor  string `json:"py_minor"`
	Triplet  string `json:"triplet"`
	Tag      string `json:"tag"`
	Path     string `json:"path"`
	Filename string `json:"filename"`
	URL      string `json:"url"`
	MD5      string `json:"md5"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

type standaloneManifest struct {
	Files []manifestFile `json:"files"`
}

// ResolveAsset resolves a standalone tarball from the Gitee tools mirror or the
// upstream GitHub python-build-standalone release.
//
// Order follows the mirror setting: CN mirrors on -> Gitee then GitHub;
// otherwise GitHub then Gitee. There is no local-manifest or direct-URL
// override: `$FLASHCLI_HOME/python` (or a system interpreter) is the offline
// path, and FLASHCLI_PYTHON_MIRROR_BASE points at a private mirror.
func ResolveAsset(ctx context.Context, abi, triplet, tag string) (Asset, error) {
	type source struct {
		name string
		fn   func() (Asset, error)
	}
	gitee := source{"Gitee tools mirror", func() (Asset, error) { return assetFromGitee(ctx, abi, triplet, tag) }}
	github := source{"GitHub python-build-standalone", func() (Asset, error) { return assetFromGitHub(ctx, abi, triplet, tag) }}
	order := []source{github, gitee}
	if mirror.Enabled() {
		order = []source{gitee, github}
	}
	var attempts []string
	for _, s := range order {
		asset, err := s.fn()
		if err == nil {
			return asset, nil
		}
		attempts = append(attempts, s.name+": "+err.Error())
	}
	return Asset{}, fmt.Errorf("no python-standalone asset for %s/%s (tag %s); tried %s; set FLASHCLI_PYTHON_MIRROR_BASE to use a private mirror", abi, triplet, tag, strings.Join(attempts, "; "))
}

func giteeMirrorBase(tag string) string {
	base := strings.TrimSpace(os.Getenv("FLASHCLI_PYTHON_MIRROR_BASE"))
	if base == "" {
		base = DefaultGiteeMirrorBase
	}
	if strings.Contains(base, "%s") {
		base = fmt.Sprintf(base, tag)
	}
	return strings.TrimRight(base, "/")
}

func assetFromGitee(ctx context.Context, abi, triplet, tag string) (Asset, error) {
	manifestURL := giteeMirrorBase(tag) + "/" + manifestName
	blob, err := downloadText(ctx, manifestURL, 4<<20)
	if err != nil {
		return Asset{}, err
	}
	var m standaloneManifest
	if err := json.Unmarshal([]byte(blob), &m); err != nil {
		return Asset{}, fmt.Errorf("parse %s: %w", manifestURL, err)
	}
	asset, err := matchAsset(m, abi, triplet)
	if err != nil {
		return Asset{}, err
	}
	if strings.TrimSpace(asset.SHA256) == "" {
		// The mirror manifest is our own publication; refusing an entry without
		// a SHA-256 keeps a private/stale mirror from installing an unverified
		// interpreter (the GitHub fallback always carries SHA256SUMS).
		return Asset{}, fmt.Errorf("mirror manifest %s has no sha256 for %s", manifestURL, asset.Filename)
	}
	if asset.URL != "" {
		base, err := url.Parse(manifestURL)
		if err == nil {
			if rel, perr := url.Parse(asset.URL); perr == nil {
				asset.URL = base.ResolveReference(rel).String()
			}
		}
	}
	if asset.URL == "" {
		asset.URL = giteeMirrorBase(tag) + "/" + asset.Filename
	}
	return asset, nil
}

func matchAsset(m standaloneManifest, abi, triplet string) (Asset, error) {
	for _, f := range m.Files {
		if f.PyMinor == abi && f.Triplet == triplet {
			name := f.Filename
			if name == "" {
				name = filepath.Base(f.Path)
			}
			return Asset{PyMinor: abi, Triplet: triplet, Tag: f.Tag, Filename: name, URL: f.URL, MD5: f.MD5, SHA256: f.SHA256, Size: f.Size}, nil
		}
	}
	return Asset{}, fmt.Errorf("no %s/%s entry in manifest", abi, triplet)
}

// assetFromGitHub falls back to the upstream python-build-standalone release
// when the Gitee tools mirror is unavailable or domestic mirrors are disabled.
// Release assets carry a SHA256SUMS file, so the download remains
// integrity-checked.
func assetFromGitHub(ctx context.Context, abi, triplet, tag string) (Asset, error) {
	api := strings.TrimRight(strings.TrimSpace(os.Getenv("FLASHCLI_PYTHON_STANDALONE_GITHUB_API")), "/")
	if api == "" {
		api = "https://api.github.com"
	}
	repo := strings.TrimSpace(os.Getenv("FLASHCLI_PYTHON_STANDALONE_GITHUB_REPO"))
	if repo == "" {
		repo = "astral-sh/python-build-standalone"
	}
	releaseURL := fmt.Sprintf("%s/repos/%s/releases/tags/%s", api, repo, url.PathEscape(tag))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseURL, nil)
	if err != nil {
		return Asset{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "flashcli")
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return Asset{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Asset{}, fmt.Errorf("release %s: HTTP %d", releaseURL, resp.StatusCode)
	}
	var release struct {
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Size               int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&release); err != nil {
		return Asset{}, err
	}
	prefix := "cpython-3." + abi[1:] + "."
	suffix := "-" + triplet + "-install_only.tar.gz"
	chosen := ""
	chosenURL := ""
	chosenSize := int64(0)
	sumsURL := ""
	for _, asset := range release.Assets {
		if asset.Name == "SHA256SUMS" {
			sumsURL = asset.BrowserDownloadURL
		}
		if !strings.HasPrefix(asset.Name, prefix) || !strings.HasSuffix(asset.Name, suffix) || strings.Contains(asset.Name, "_stripped") {
			continue
		}
		if chosen == "" || asset.Name > chosen {
			chosen, chosenURL, chosenSize = asset.Name, asset.BrowserDownloadURL, asset.Size
		}
	}
	if chosen == "" {
		return Asset{}, fmt.Errorf("no %s/%s asset in release %s", abi, triplet, tag)
	}
	if sumsURL == "" {
		return Asset{}, fmt.Errorf("release %s has no SHA256SUMS asset; refusing an unverified Python download", tag)
	}
	data, err := downloadText(ctx, sumsURL, 2<<20)
	if err != nil {
		return Asset{}, fmt.Errorf("fetch SHA256SUMS: %w", err)
	}
	sum := checksumFor(data, chosen)
	if sum == "" {
		return Asset{}, fmt.Errorf("SHA256SUMS has no entry for %s", chosen)
	}
	return Asset{PyMinor: abi, Triplet: triplet, Tag: tag, Filename: chosen, URL: chosenURL, SHA256: sum, Size: chosenSize}, nil
}

func downloadText(ctx context.Context, url string, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "flashcli")
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func checksumFor(sums, filename string) string {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == filename {
			return fields[0]
		}
	}
	return ""
}

// InstallStandalone downloads and extracts standalone Python under Root().
func InstallStandalone(ctx context.Context, abi string, quiet bool) (string, error) {
	root := Root()
	mmStr := mm(abi)
	dest := filepath.Join(root, mmStr)
	if bin, ok := installedBin(dest, abi); ok {
		return bin, nil
	}
	triplet, err := Triplet()
	if err != nil {
		return "", err
	}
	tag := strings.TrimSpace(os.Getenv("FLASHCLI_PYTHON_STANDALONE_TAG"))
	if tag == "" {
		tag = DefaultStandaloneTag
	}
	asset, err := ResolveAsset(ctx, abi, triplet, tag)
	if err != nil {
		return "", err
	}

	cacheDir := filepath.Join(root, ".cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", errs.Wrap("create "+cacheDir, err)
	}
	tarball := filepath.Join(cacheDir, fmt.Sprintf("cpython-%s-%s.tar.gz", mmStr, tag))
	if !quiet {
		progress.NoteCtx(ctx, "python: downloading %s (%s)", asset.Filename, progress.FormatBytes(asset.Size))
	}
	if err := downloadFile(ctx, asset.URL, tarball, asset.MD5, asset.Size); err != nil {
		return "", errs.Wrap("download "+asset.Filename, err)
	}
	if asset.SHA256 != "" {
		got, err := fileSHA256(tarball)
		if err != nil || !strings.EqualFold(got, asset.SHA256) {
			_ = os.Remove(tarball)
			if err != nil {
				return "", err
			}
			return "", fmt.Errorf("python-standalone SHA256 mismatch (expected %s, got %s); retry or switch mirror", asset.SHA256, got)
		}
	}
	if err := os.RemoveAll(dest); err != nil {
		return "", errs.Wrap("replace "+dest, err)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", errs.Wrap("create "+dest, err)
	}
	if err := extractPython(tarball, dest); err != nil {
		return "", errs.Wrap("extract "+asset.Filename, err)
	}
	bin, ok := installedBin(dest, abi)
	if !ok {
		return "", fmt.Errorf("python-standalone extract produced no Python %s interpreter under %s; remove it and retry", mm(abi), dest)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dest, "bin", "python"+mmStr)
		if _, err := os.Lstat(link); err != nil {
			_ = os.Symlink(filepath.Base(bin), link)
		}
	}
	RegisterPythonBin(abi, bin)
	return bin, nil
}

func installedBin(dest, abi string) (string, bool) {
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			filepath.Join(dest, "python.exe"),
			filepath.Join(dest, "Scripts", "python.exe"),
		}
	} else {
		binDir := filepath.Join(dest, "bin")
		for _, name := range []string{"python" + mm(abi), "python3", "python"} {
			candidates = append(candidates, filepath.Join(binDir, name))
		}
	}
	for _, candidate := range candidates {
		if isExecutable(candidate) && reportsMinor(candidate, abi) {
			abs, err := filepath.Abs(candidate)
			if err == nil {
				return abs, true
			}
			return candidate, true
		}
	}
	return "", false
}

// RegisterPythonBin sets and persists FLASHCLI_PY<abi>_BIN.
func RegisterPythonBin(abi, bin string) {
	varName := "FLASHCLI_PY" + abi + "_BIN"
	_ = os.Setenv(varName, bin)
	path := EnvFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	var lines []string
	if blob, err := os.ReadFile(path); err == nil {
		for _, ln := range strings.Split(string(blob), "\n") {
			if strings.HasPrefix(strings.TrimSpace(ln), "export "+varName+"=") {
				continue
			}
			if strings.TrimSpace(ln) != "" {
				lines = append(lines, ln)
			}
		}
	}
	lines = append(lines, fmt.Sprintf("export %s=%s", varName, bin))
	_ = os.WriteFile(path, []byte("# Generated by flashcli — bundle runtime Python interpreters\n"+strings.Join(lines, "\n")+"\n"), 0o644)
}

func downloadFile(ctx context.Context, url, dest, wantMD5 string, size int64) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		st := progress.StartWithSink("python", filepath.Base(dest), progress.SinkFromContext(ctx))
		st.Totals(1, size)
		err := downloadFileOnce(ctx, url, dest, wantMD5, st.Add)
		if err == nil {
			st.Done()
			return nil
		}
		lastErr = err
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	}
	return lastErr
}

func downloadFileOnce(ctx context.Context, url, dest, wantMD5 string, onBytes func(int)) error {
	if url == "" {
		return fmt.Errorf("empty python-standalone URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return errs.Wrap("download python-standalone", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("download python-standalone: HTTP %d", resp.StatusCode)
		if hint := errs.HTTPHint(resp.StatusCode); hint != "" {
			msg += ": " + hint
		}
		return errors.New(msg)
	}
	tmp := dest + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return errs.Wrap("write "+tmp, err)
	}
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				_ = os.Remove(tmp)
				return errs.Wrap("write "+tmp, werr)
			}
			if onBytes != nil {
				onBytes(n)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			_ = os.Remove(tmp)
			return errs.Wrap("read python-standalone", rerr)
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return errs.Wrap("write "+tmp, err)
	}
	if wantMD5 != "" {
		got, err := fileMD5(tmp)
		if err != nil || !strings.EqualFold(got, wantMD5) {
			size := int64(0)
			if info, serr := os.Stat(tmp); serr == nil {
				size = info.Size()
			}
			_ = os.Remove(tmp)
			return fmt.Errorf("python-standalone checksum mismatch (expected %s, got %s, %d bytes); retry or switch mirror", wantMD5, got, size)
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		return errs.Wrap("rename python-standalone into "+filepath.Dir(dest), err)
	}
	return nil
}

func extractPython(tarball, dest string) error {
	f, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name != "python" && !strings.HasPrefix(name, "python/") {
			continue
		}
		rel := strings.TrimPrefix(name, "python")
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			continue
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if !strings.HasPrefix(target, filepath.Clean(dest)+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe path in tarball: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)|0o700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := writeFileFromTar(target, tr, os.FileMode(hdr.Mode)); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if runtime.GOOS == "windows" {
				// Windows python-build-standalone archives do not need Unix
				// symlinks; creating them can fail without developer mode.
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		case tar.TypeLink:
			linkRel := strings.TrimPrefix(strings.TrimPrefix(hdr.Linkname, "python"), "/")
			src := filepath.Join(dest, filepath.FromSlash(linkRel))
			if err := os.Link(src, target); err != nil {
				// Fall back to copy when hardlink source ordering/paths differ.
				_ = copyFile(src, target)
			}
		}
	}
	return nil
}

func writeFileFromTar(target string, r io.Reader, mode os.FileMode) error {
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func fileMD5(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	return p
}
