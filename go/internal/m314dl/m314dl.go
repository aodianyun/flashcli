// Package m314dl locates or provisions the m314dl download accelerator.
//
// m314dl is not shipped with flashcli releases: it is resolved from
// FLASHCLI_M314DL_BIN / PATH / a previously provisioned copy, and otherwise
// downloaded on demand from the flashcli Gitee mirror (CN) or the upstream
// GitHub release. Everything is pinned to a version and verified with SHA-256.
//
// A failure here is never fatal for a model download: the weights package
// falls back to the built-in ranged downloader. See docs/environment.md.
package m314dl

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/errs"
	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/progress"
)

// DefaultVersion is the m314dl release pin. Bump it together with the Gitee
// mirror (scripts/mirror_m314dl.sh) and the SHA-256 table below.
const DefaultVersion = "0.3.19"

// MinVersion is the oldest release whose RPC API we use.
const MinVersion = "0.3.19"

// HTTPClient is replaceable in tests. The timeout covers one 3.5 MiB asset on
// a slow link; callers still bound each mirror with its own context deadline.
var HTTPClient = &http.Client{Timeout: 2 * time.Minute}

// provisionTimeout bounds one mirror attempt so an unreachable host cannot
// delay the model download for long before the built-in fallback.
const provisionTimeout = 45 * time.Second

// MirrorBase is the Gitee release that mirrors the pinned upstream assets.
var MirrorBase = "https://gitee.com/aodiansoft/flashcli-tools/releases/download/tools-m314dl-v%s"

// UpstreamBase is the upstream GitHub release.
var UpstreamBase = "https://github.com/m314dev/m314dl/releases/download/v%s"

// checksums holds the SHA-256 of every v0.3.19 asset. Pinning the hash means a
// mirror (or proxy) can accelerate the transfer but cannot replace the binary.
var checksums = map[string]string{
	"m314dl_0.3.19_darwin_amd64.tar.gz": "d1ec21e93652e5c2c0b2ebed3ce6796eec0793e7b322260b7008fde52de39c01",
	"m314dl_0.3.19_darwin_arm64.tar.gz": "7b2fefa945969a7d426c8034b1a12dd34013007e1e92bcaa88e74b56a254265a",
	"m314dl_0.3.19_linux_amd64.tar.gz":  "797320430f2888e7a8e74243ef6df0c6e148ddb780ed31dd28a4c30cc5905f1e",
	"m314dl_0.3.19_linux_arm64.tar.gz":  "6a615074e30365bf17d0f7abe0bfe994b25da1c9d41e802c39e14cd314588f31",
	"m314dl_0.3.19_linux_armv7.tar.gz":  "4a3308144a8b418d55c3f967242165cefd420ade631c4bf72150c16a58ad5b51",
	"m314dl_0.3.19_windows_amd64.zip":   "1961034fbcc1a94c1b0786c1d5eb13d2d143e569a2f2b135df238277ae31b2d2",
	"m314dl_0.3.19_windows_arm64.zip":   "006cd2fb5b53edae5ef6759d35ae9168d3d518f0080ef3910cce6477f8b54358",
}

// Version runs `<bin> -version` and returns the version token. Upstream
// development builds print "m314dl dev", so the result may be "dev".
func Version(ctx context.Context, bin string) (string, error) {
	out, err := exec.CommandContext(ctx, bin, "-version").Output()
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return "", fmt.Errorf("unexpected m314dl -version output: %q", strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(fields[1]), nil
}

// AtLeast reports whether version >= min. "dev" is accepted as newer.
func AtLeast(version, min string) bool {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	min = strings.TrimPrefix(strings.TrimSpace(min), "v")
	if version == "dev" {
		return true
	}
	a, okA := parse(version)
	b, okB := parse(min)
	if !okA || !okB {
		return false
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

func parse(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return out, false
	}
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(leadingInt(parts[i]))
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func leadingInt(s string) string {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	return s[:end]
}

// Ensure resolves a usable m314dl binary, provisioning one when allowed.
func Ensure(ctx context.Context, quiet, autoInstall bool) (string, error) {
	if bin := strings.TrimSpace(os.Getenv("FLASHCLI_M314DL_BIN")); bin != "" {
		if err := check(ctx, bin); err != nil {
			return "", fmt.Errorf("FLASHCLI_M314DL_BIN=%s: %w", bin, err)
		}
		return bin, nil
	}
	if bin, err := exec.LookPath("m314dl"); err == nil {
		if err := check(ctx, bin); err == nil {
			return bin, nil
		}
	}
	if bin, ok := provisioned(); ok {
		if err := check(ctx, bin); err == nil {
			return bin, nil
		}
	}
	if !autoInstall || envFalse("FLASHCLI_M314DL_AUTO_INSTALL") {
		return "", fmt.Errorf("m314dl not found (set FLASHCLI_M314DL_BIN, install m314dl, or allow auto-install)")
	}
	ver := strings.TrimSpace(os.Getenv("FLASHCLI_M314DL_VERSION"))
	if ver == "" {
		ver = DefaultVersion
	}
	return Provision(ctx, ver, quiet)
}

func check(ctx context.Context, bin string) error {
	v, err := Version(ctx, bin)
	if err != nil {
		return err
	}
	if v != "dev" && !AtLeast(v, MinVersion) {
		return fmt.Errorf("m314dl %s is older than required %s", v, MinVersion)
	}
	return nil
}

func envFalse(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

func toolsDir(version string) string {
	return filepath.Join(paths.Home(), "tools", "m314dl", version)
}

// provisioned returns a previously provisioned binary, newest version first.
func provisioned() (string, bool) {
	root := filepath.Join(paths.Home(), "tools", "m314dl")
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", false
	}
	var versions []string
	for _, e := range entries {
		if e.IsDir() && AtLeast(e.Name(), MinVersion) {
			versions = append(versions, e.Name())
		}
	}
	if len(versions) == 0 {
		return "", false
	}
	sort.Slice(versions, func(i, j int) bool { return versionLess(versions[i], versions[j]) })
	for i := len(versions) - 1; i >= 0; i-- {
		bin := filepath.Join(root, versions[i], binaryName())
		if info, err := os.Stat(bin); err == nil && !info.IsDir() {
			return bin, true
		}
	}
	return "", false
}

func versionLess(a, b string) bool {
	x, _ := parse(a)
	y, _ := parse(b)
	for i := 0; i < 3; i++ {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

func binaryName() string {
	return binaryNameFor(runtime.GOOS)
}

func binaryNameFor(goos string) string {
	if goos == "windows" {
		return "m314dl.exe"
	}
	return "m314dl"
}

// assetName is the upstream release asset for this platform.
func assetName(version string) (string, error) {
	return assetNameFor(version, runtime.GOOS, runtime.GOARCH)
}

// assetNameFor resolves the upstream release asset for explicit host facts.
func assetNameFor(version, goos, goarch string) (string, error) {
	arch := goarch
	if arch == "arm" {
		arch = "armv7"
	}
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	switch goos {
	case "linux", "darwin":
	case "windows":
	default:
		return "", fmt.Errorf("m314dl has no release for %s/%s", goos, goarch)
	}
	switch arch {
	case "amd64", "arm64", "armv7":
	default:
		return "", fmt.Errorf("m314dl has no release for %s/%s", goos, goarch)
	}
	return fmt.Sprintf("m314dl_%s_%s_%s.%s", version, goos, arch, ext), nil
}

// bases returns the download mirrors in priority order.
//
// FLASHCLI_M314DL_BASE entries always come first. After that the order follows
// the domestic-mirror setting: CN mirrors on -> Gitee then GitHub; otherwise
// GitHub then Gitee.
func bases(version string) []string {
	var out []string
	for _, b := range strings.Split(os.Getenv("FLASHCLI_M314DL_BASE"), ",") {
		if b = strings.TrimSpace(b); b != "" {
			out = append(out, strings.TrimRight(b, "/"))
		}
	}
	mirrorURL := fmt.Sprintf(MirrorBase, version)
	upstreamURL := fmt.Sprintf(UpstreamBase, version)
	if mirror.Enabled() {
		return append(out, mirrorURL, upstreamURL)
	}
	return append(out, upstreamURL, mirrorURL)
}

// Provision downloads m314dl <version>, verifies it, and extracts the binary.
func Provision(ctx context.Context, version string, quiet bool) (string, error) {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	asset, err := assetName(version)
	if err != nil {
		return "", err
	}
	var errs []string
	for _, base := range bases(version) {
		bctx, cancel := context.WithTimeout(ctx, provisionTimeout)
		bin, err := provisionFrom(bctx, base, version, asset, quiet)
		cancel()
		if err == nil {
			return bin, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", base, err))
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	return "", fmt.Errorf("cannot provision m314dl %s:\n  %s", version, strings.Join(errs, "\n  "))
}

func provisionFrom(ctx context.Context, base, version, asset string, quiet bool) (string, error) {
	sum := pinnedSum(asset)
	if sum == "" {
		// Unknown version/platform: use the release's checksums.txt. The
		// mirror must serve it next to the asset.
		sums, err := fetchChecksums(ctx, base)
		if err != nil {
			return "", err
		}
		sum = sums[asset]
	}
	if sum == "" {
		return "", fmt.Errorf("no sha256 for %s", asset)
	}
	if !quiet {
		progress.NoteCtx(ctx, "m314dl: provisioning %s from %s", version, base)
	}
	tmp, err := os.CreateTemp("", "m314dl-*."+archiveExt(asset))
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := download(ctx, base+"/"+asset, tmp); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := verifyFile(tmpName, sum); err != nil {
		return "", err
	}
	bin, err := extractBinary(tmpName, toolsDir(version))
	if err != nil {
		return "", err
	}
	if err := check(ctx, bin); err != nil {
		return "", err
	}
	if !quiet {
		progress.NoteCtx(ctx, "m314dl: installed %s", paths.Display(bin))
	}
	return bin, nil
}

func pinnedSum(asset string) string {
	if v := strings.TrimSpace(os.Getenv("FLASHCLI_M314DL_SHA256")); v != "" {
		return strings.ToLower(v)
	}
	return checksums[asset]
}

func archiveExt(asset string) string {
	if strings.HasSuffix(asset, ".zip") {
		return "zip"
	}
	return "tar.gz"
}

// fetchChecksums reads the release's checksums.txt (sha256sum format).
func fetchChecksums(ctx context.Context, base string) (map[string]string, error) {
	blob, err := fetchBytes(ctx, base+"/checksums.txt")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(blob), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		out[strings.TrimPrefix(fields[1], "*")] = strings.ToLower(fields[0])
	}
	return out, nil
}

func download(ctx context.Context, rawURL string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return errs.Wrap("download m314dl", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("download %s: HTTP %d", rawURL, resp.StatusCode)
		if hint := errs.HTTPHint(resp.StatusCode); hint != "" {
			msg += ": " + hint
		}
		return errors.New(msg)
	}
	if _, err = io.Copy(w, resp.Body); err != nil {
		return errs.Wrap("download m314dl", err)
	}
	return nil
}

func fetchBytes(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return nil, errs.Wrap("fetch "+rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("fetch %s: HTTP %d", rawURL, resp.StatusCode)
		if hint := errs.HTTPHint(resp.StatusCode); hint != "" {
			msg += ": " + hint
		}
		return nil, errors.New(msg)
	}
	blob, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, errs.Wrap("read "+rawURL, err)
	}
	return blob, nil
}

func verifyFile(path, wantHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, wantHex) {
		return fmt.Errorf("m314dl checksum mismatch: got %s want %s", got, wantHex)
	}
	return nil
}

func extractBinary(archivePath, destDir string) (string, error) {
	if strings.HasSuffix(archivePath, ".zip") {
		return extractZipBinary(archivePath, destDir)
	}
	return extractTarGzBinary(archivePath, destDir)
}

func extractTarGzBinary(archivePath, destDir string) (string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	want := binaryName()
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != want {
			continue
		}
		return writeBinary(tr, destDir)
	}
	return "", fmt.Errorf("m314dl binary not found in archive")
}

func extractZipBinary(archivePath, destDir string) (string, error) {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	want := binaryName()
	for _, f := range zr.File {
		if filepath.Base(filepath.ToSlash(f.Name)) != want {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		return writeBinary(rc, destDir)
	}
	return "", fmt.Errorf("m314dl binary not found in archive")
}

func writeBinary(r io.Reader, destDir string) (string, error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(destDir, binaryName())
	tmp := dest + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return dest, nil
}
