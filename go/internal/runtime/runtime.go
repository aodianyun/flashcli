// Package runtime tracks per-bundle runtime identity and the bundle venv
// used when the Go host re-execs into flashcli_bundle.infer.
package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path"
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
	s = normalizeLocalPathFor(runtime.GOOS, s)
	abs, err := filepath.Abs(s)
	if err != nil {
		return s
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		real = abs
	}
	// Go's EvalSymlinks resolves POSIX symlinks but may leave a Windows
	// directory junction (reparse point) as the link path. os.Readlink does
	// resolve those junctions, so follow any remaining link chain explicitly.
	for i := 0; i < 16; i++ {
		target, err := os.Readlink(real)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(real), target)
		}
		target = filepath.Clean(target)
		if next, err := filepath.EvalSymlinks(target); err == nil {
			target = next
		}
		if target == real {
			break
		}
		real = target
	}
	if runtime.GOOS == "windows" {
		real = normalizeWindowsNamespace(real)
	}
	return real
}

// normalizeWindowsNamespace removes Win32 object-manager prefixes which can
// leak from os.Readlink/EvalSymlinks even though the path still names an
// ordinary drive or UNC path. Python Path.resolve returns the ordinary form,
// so keeping `\\?\Global\D:\...` here would produce a different bundle id.
func normalizeWindowsNamespace(p string) string {
	const globalPrefix = `\\?\Global\`
	if len(p) > len(globalPrefix) && strings.EqualFold(p[:len(globalPrefix)], globalPrefix) {
		rest := p[len(globalPrefix):]
		if len(rest) >= 2 && rest[1] == ':' {
			return rest
		}
		if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
			return `\\` + rest[4:]
		}
	}
	const uncPrefix = `\\?\UNC\`
	if len(p) >= len(uncPrefix) && strings.EqualFold(p[:len(uncPrefix)], uncPrefix) {
		return `\\` + p[len(uncPrefix):]
	}
	const extendedPrefix = `\\?\`
	if len(p) > len(extendedPrefix) && strings.EqualFold(p[:len(extendedPrefix)], extendedPrefix) {
		rest := p[len(extendedPrefix):]
		if len(rest) >= 2 && rest[1] == ':' {
			return rest
		}
	}
	return p
}

// normalizeLocalPathFor lexically normalizes a local path for explicit host OS
// facts. POSIX paths use '/' as the only separator; Windows paths accept both
// '/' and '\' and preserve drive, UNC, and device volume prefixes.
func normalizeLocalPathFor(goos, p string) string {
	if goos == "windows" {
		return cleanWindowsLocalPath(p)
	}
	return path.Clean(p)
}

func cleanWindowsLocalPath(p string) string {
	s := strings.ReplaceAll(p, "/", `\`)
	if s == "" {
		return "."
	}
	volLen := windowsVolumeLen(s)
	vol, rest := s[:volLen], s[volLen:]
	if rest == "" {
		if volLen > 1 && strings.HasPrefix(vol, `\\`) {
			return vol
		}
		return s + "."
	}
	cleaned := path.Clean(strings.ReplaceAll(rest, `\`, "/"))
	return vol + strings.ReplaceAll(cleaned, "/", `\`)
}

// windowsVolumeLen returns the length of the leading Windows volume prefix
// (drive letter, UNC host/share, or device component) after separators have
// been normalized to '\'.
func windowsVolumeLen(s string) int {
	switch {
	case len(s) >= 2 && s[1] == ':':
		return 2
	case len(s) == 0 || s[0] != '\\':
		return 0
	case len(s) >= 8 && strings.EqualFold(s[:8], `\\?\UNC\`):
		return uncVolumeLen(s, 8)
	case len(s) >= 8 && strings.EqualFold(s[:8], `\\.\UNC\`):
		return uncVolumeLen(s, 8)
	case len(s) >= 2 && s[1] == '\\':
		return uncVolumeLen(s, 2)
	}
	return 0
}

func uncVolumeLen(s string, prefixLen int) int {
	count := 0
	for i := prefixLen; i < len(s); i++ {
		if s[i] == '\\' {
			count++
			if count == 2 {
				return i
			}
		}
	}
	return len(s)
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
	return venvPythonFor(runtime.GOOS, runtimeID)
}

// venvPythonFor selects the interpreter layout for explicit host OS facts.
func venvPythonFor(goos, runtimeID string) (string, error) {
	root := VenvDir(runtimeID)
	if goos == "windows" {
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
