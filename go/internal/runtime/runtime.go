// Package runtime tracks per-bundle runtime identity and the bundle venv.
//
// Mirrors src/flashcli/bundle/runtime_id.py + marker.py + runtime/bundle_venv.py
// enough for the Go host to re-exec into “flashcli_bundle.infer“.
package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

var safeRe = regexp.MustCompile(`[^A-Za-z0-9._+\-]+`)

// IDFromRepo returns "<name>-<sha12>" for a FlashHub repo URL.
func IDFromRepo(repoURL, bundleName string) string {
	return safeName(bundleName) + "-" + digest(repoURL)
}

// IDFromPath returns "<name>-local-<sha12>" for a local bundle directory. The
// path is canonicalized (expanduser + absolute + symlink-resolved) to match
// flashcli_bundle.preset_ref.local_bundle_id (Path.expanduser().resolve()).
func IDFromPath(path, bundleName string) string {
	return safeName(bundleName) + "-local-" + digest(canonicalPath(path))
}

// canonicalPath mirrors the protocol's Path.expanduser().resolve().
func canonicalPath(p string) string {
	s := strings.TrimSpace(p)
	if strings.HasPrefix(s, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			s = filepath.Join(home, s[2:])
		}
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		return s
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func safeName(name string) string {
	safe := strings.Trim(safeRe.ReplaceAllString(strings.TrimSpace(name), "-"), "-")
	if safe == "" {
		return "bundle"
	}
	return safe
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(sum[:])[:12]
}

// Dir returns the runtime directory under FLASHCLI_RUNTIMES_DIR.
func Dir(runtimeID string) string {
	return filepath.Join(paths.Runtimes(), runtimeID)
}

// VenvDir/VenvPython/FingerprintPath locate the bundle venv.
func VenvDir(runtimeID string) string  { return filepath.Join(Dir(runtimeID), "venv") }
func FingerprintPath(id string) string { return filepath.Join(Dir(id), ".venv-fingerprint") }

// VenvPython returns the venv interpreter path (python3 preferred on Unix,
// Scripts\python.exe on Windows).
func VenvPython(runtimeID string) (string, error) {
	root := VenvDir(runtimeID)
	if runtime.GOOS == "windows" {
		candidate := filepath.Join(root, "Scripts", "python.exe")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
		return "", os.ErrNotExist
	}
	for _, name := range []string{"python3", "python"} {
		candidate := filepath.Join(root, "bin", name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", os.ErrNotExist
}

// MarkerPath is the .runtime.json location.
func MarkerPath(runtimeID string) string { return filepath.Join(Dir(runtimeID), ".runtime.json") }

// ReadMarker returns the runtime marker map, or nil.
func ReadMarker(runtimeID string) map[string]any {
	blob, err := os.ReadFile(MarkerPath(runtimeID))
	if err != nil {
		return nil
	}
	var data map[string]any
	if err := json.Unmarshal(blob, &data); err != nil {
		return nil
	}
	return data
}

// WriteMarker writes the runtime marker.
func WriteMarker(runtimeID string, data map[string]any) error {
	if err := os.MkdirAll(Dir(runtimeID), 0o755); err != nil {
		return err
	}
	blob, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	path := MarkerPath(runtimeID)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(blob, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// InBundleVenv reports whether the current process is the re-exec'd infer.
func InBundleVenv(runtimeID string) bool {
	if os.Getenv("FLASHCLI_IN_BUNDLE_VENV") != "1" {
		return false
	}
	if runtimeID != "" && os.Getenv("FLASHCLI_RUNTIME_ID") != runtimeID {
		return false
	}
	return true
}

// PresetMarkerName is the bundle preset marker filename.
const PresetMarkerName = ".flashcli_bundle.json"

// PresetMarkerPath is Bundles()/<cacheKey>/.flashcli_bundle.json.
func PresetMarkerPath(cacheKey string) string {
	return filepath.Join(paths.Bundles(), filepath.FromSlash(cacheKey), PresetMarkerName)
}

// WritePresetMarker writes the bundle preset marker.
func WritePresetMarker(cacheKey string, data map[string]any) error {
	path := PresetMarkerPath(cacheKey)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	payload := map[string]any{}
	for k, v := range data {
		payload[k] = v
	}
	payload["cache_key"] = cacheKey
	blob, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	// Atomic write: a crash must not leave an empty marker that makes the
	// bundle invisible in /api/v1/models and skips future syncs.
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(blob, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ReadPresetMarker reads a bundle preset marker, or nil.
func ReadPresetMarker(cacheKey string) map[string]any {
	blob, err := os.ReadFile(PresetMarkerPath(cacheKey))
	if err != nil {
		return nil
	}
	var data map[string]any
	if json.Unmarshal(blob, &data) != nil {
		return nil
	}
	return data
}
