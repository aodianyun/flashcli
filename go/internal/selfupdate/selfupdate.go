// Package selfupdate downloads, verifies and atomically installs a new
// flashcli-go binary. Mirrors the release/checksum model of scripts/release_*.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/errs"
)

// AssetName is the stable release artifact filename for a platform.
func AssetName(goos, goarch string) string {
	name := fmt.Sprintf("flashcli-%s-%s", goos, goarch)
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// HostAssetName is the release artifact name for the current host. The host
// runtime lookup stays in this platform boundary so callers never inspect GOOS.
func HostAssetName() string { return AssetName(runtime.GOOS, runtime.GOARCH) }

// ParseChecksums parses "<hex>  <name>" lines (sha256sum format).
func ParseChecksums(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		out[name] = strings.ToLower(fields[0])
	}
	return out
}

// Verify checks data against an expected lowercase hex sha256.
func Verify(data []byte, wantHex string) error {
	wantHex = strings.ToLower(strings.TrimSpace(wantHex))
	if wantHex == "" {
		return errors.New("empty expected checksum")
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != wantHex {
		return fmt.Errorf("checksum mismatch: got %s want %s", got, wantHex)
	}
	return nil
}

// Download fetches a URL into memory.
func Download(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errs.Wrap("download "+url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("download %s: HTTP %d", url, resp.StatusCode)
		if hint := errs.HTTPHint(resp.StatusCode); hint != "" {
			msg += ": " + hint
		}
		return nil, errors.New(msg)
	}
	blob, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, errs.Wrap("read "+url, err)
	}
	return blob, nil
}

// Replace atomically installs data as target, preserving the executable bit.
// On Windows, a running executable is first renamed to "<target>.old" and
// removed by CleanupOld on a later launch.
func Replace(target string, data []byte) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".flashcli-update-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := prepareReplacement(tmpName); err != nil {
		return err
	}
	return replaceFile(tmpName, target)
}

// CleanupOld removes a previous Windows executable left by a self-update.
func CleanupOld(target string) { cleanupOld(target) }

// Executable returns the resolved path of the running binary (symlinks resolved).
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return exe, nil
	}
	return resolved, nil
}

type releaseInfo struct {
	TagName string `json:"tag_name"`
	Name    string `json:"name"`
}

// LatestVersion queries a GitHub-compatible releases API and returns the tag
// with a leading "v" stripped.
func LatestVersion(ctx context.Context, client *http.Client, apiURL string) (string, error) {
	blob, err := Download(ctx, client, apiURL)
	if err != nil {
		return "", err
	}
	var info releaseInfo
	if err := json.Unmarshal(blob, &info); err != nil {
		return "", fmt.Errorf("parse release JSON: %w", err)
	}
	tag := strings.TrimSpace(info.TagName)
	if tag == "" {
		tag = strings.TrimSpace(info.Name)
	}
	if tag == "" {
		return "", errors.New("release JSON has no tag_name")
	}
	return strings.TrimPrefix(tag, "v"), nil
}

// ReleaseURL joins a base URL, version and asset name.
func ReleaseURL(base, version, asset string) string {
	return strings.TrimRight(base, "/") + "/v" + strings.TrimPrefix(version, "v") + "/" + asset
}
