// Package native discovers and validates Python native extension modules
// directly inside a selected runtime directory. Runtime-cell selection already
// binds the directory to an OS, architecture, accelerator, and Python ABI, so
// compatibility is decided by manifest/runtime selection and extension family,
// not by an individual .so/.pyd filename.
package native

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/preflight"
)

var nativeSuffixes = []string{".so", ".pyd"}

func nativeSuffix(name string) string {
	lower := strings.ToLower(name)
	for _, suffix := range nativeSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return suffix
		}
	}
	return ""
}

func stripNativeSuffix(name string) string {
	if suffix := nativeSuffix(name); suffix != "" {
		return name[:len(name)-len(suffix)]
	}
	return name
}

// LogicalModuleName returns the Python import name for a native extension
// file. Supported layouts include:
//
//	flash_rt_fa2.pyd
//	flash_rt_fa2.cp312-win_amd64.pyd
//	flash_rt_fa2.cpython-312-x86_64-linux-gnu.so
//	flash_rt_fa2-a3bd539-sm89-cu130-linux-x86_64-py312.so
//
// The first '.' (CPython tags) or '-' (FlashRT build tags) ends the import
// name. Only the extension family is inspected during discovery.
func LogicalModuleName(filename string) string {
	stem := stripNativeSuffix(filepath.Base(filename))
	if stem == "" || strings.HasPrefix(stem, ".") {
		return ""
	}
	if i := strings.IndexAny(stem, ".-"); i >= 0 {
		return stem[:i]
	}
	return stem
}

func soFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && nativeSuffix(e.Name()) != "" {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// DiscoverModuleBases returns FlashRT extension modules in a selected runtime
// directory. Build/ABI tags in the filename are ignored, but directly loaded
// extensions keep the flash_rt* namespace; helper libraries belong in substrate/.
func DiscoverModuleBases(dir string) []string {
	seen := map[string]bool{}
	for _, name := range soFiles(dir) {
		if base := LogicalModuleName(name); strings.HasPrefix(base, "flash_rt") {
			seen[base] = true
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// NativeSOPaths returns every ELF .so path directly inside a runtime directory
// (used by the Unix host-ABI gate). Filename tags are intentionally ignored.
func NativeSOPaths(dir string) []string {
	var out []string
	for _, name := range soFiles(dir) {
		if nativeSuffix(name) != ".so" {
			continue
		}
		out = append(out, filepath.Join(dir, name))
	}
	return out
}

// ValidateRuntimeMatrix checks every non-empty manifest runtime cell for
// native .so/.pyd files. Multiple environments may share one cell.
func ValidateRuntimeMatrix(root string, runtimeMap map[string]string) []string {
	var errors []string
	seen := map[string]bool{}
	seenExt := map[string]bool{}
	keys := make([]string, 0, len(runtimeMap))
	for key := range runtimeMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, envKey := range keys {
		rel := strings.Trim(runtimeMap[envKey], "/")
		if rel == "" {
			continue
		}
		if !seen[rel] {
			seen[rel] = true
			dir := filepath.Join(root, filepath.FromSlash(rel))
			errors = append(errors, ValidateRuntimeCell(root, rel, dir)...)
		}
		extKey := rel + "|" + envKey
		if !seenExt[extKey] {
			seenExt[extKey] = true
			errors = append(errors, validateRuntimeExtensions(root, envKey, rel)...)
		}
	}
	sort.Strings(errors)
	return errors
}

// ValidateRuntimeMatrixOptional checks that every declared runtime directory
// exists and validates native artifacts when any are present. Directories with
// no native libraries are accepted as pure-Python environment roots.
func ValidateRuntimeMatrixOptional(root string, runtimeMap map[string]string) []string {
	var errors []string
	seen := map[string]bool{}
	seenExt := map[string]bool{}
	keys := make([]string, 0, len(runtimeMap))
	for key := range runtimeMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, envKey := range keys {
		rel := strings.Trim(runtimeMap[envKey], "/")
		if rel == "" {
			continue
		}
		if !seen[rel] {
			seen[rel] = true
			dir := filepath.Join(root, filepath.FromSlash(rel))
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				errors = append(errors, "missing "+rel+"/ for runtime "+quote(rel))
				continue
			}
			if HasNativeArtifacts(dir) {
				errors = append(errors, ValidateRuntimeCell(root, rel, dir)...)
			}
		}
		extKey := rel + "|" + envKey
		if !seenExt[extKey] {
			seenExt[extKey] = true
			errors = append(errors, validateRuntimeExtensions(root, envKey, rel)...)
		}
	}
	sort.Strings(errors)
	return errors
}

// validateRuntimeExtensions enforces the publish standard: Windows runtime
// cells use .pyd native extensions, Unix cells use .so.
func validateRuntimeExtensions(root, envKey, rel string) []string {
	rel = strings.Trim(rel, "/")
	if rel == "" {
		return nil
	}
	env, err := preflight.ParseEnvKey(envKey)
	if err != nil {
		return nil
	}
	expected := ""
	switch strings.ToLower(env.OSName) {
	case "windows":
		expected = ".pyd"
	case "linux", "darwin":
		expected = ".so"
	default:
		return nil
	}
	dir := filepath.Join(root, filepath.FromSlash(rel))
	var errors []string
	for _, name := range soFiles(dir) {
		if got := nativeSuffix(name); got != expected {
			errors = append(errors, rel+"/"+name+": "+envKey+" requires "+expected+" native artifacts, got "+got)
		}
	}
	for _, suffix := range nativeSuffixes {
		if suffix == expected {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(dir, "substrate", "*"+suffix))
		for _, match := range matches {
			relMatch, _ := filepath.Rel(root, match)
			errors = append(errors, filepath.ToSlash(relMatch)+": "+envKey+" requires "+expected+" native artifacts, got "+suffix)
		}
	}
	return errors
}

// HasNativeArtifacts reports whether a runtime directory contains native
// libraries, either directly or under substrate/.
func HasNativeArtifacts(dir string) bool {
	if len(soFiles(dir)) > 0 {
		return true
	}
	for _, suffix := range nativeSuffixes {
		matches, _ := filepath.Glob(filepath.Join(dir, "substrate", "*"+suffix))
		if len(matches) > 0 {
			return true
		}
	}
	return false
}

// ValidateRuntimeCell checks that a runtime cell directory exists and contains
// native extensions (directly, or under substrate/ for native-only cells).
// Filenames are not validated: the selected runtime cell already determines
// compatibility. Extension-family checks live in validateRuntimeExtensions.
func ValidateRuntimeCell(root, cellLabel, nativeDir string) []string {
	rel, _ := filepath.Rel(root, nativeDir)
	rel = filepath.ToSlash(rel)
	var errors []string
	if info, err := os.Stat(nativeDir); err != nil || !info.IsDir() {
		return []string{"missing " + rel + "/ for runtime " + quote(cellLabel)}
	}

	files := soFiles(nativeDir)
	for _, name := range files {
		base := LogicalModuleName(name)
		if base == "" {
			errors = append(errors, rel+"/"+name+": native extension filename has no module name")
		} else if !strings.HasPrefix(base, "flash_rt") {
			errors = append(errors, rel+"/"+name+": native extension import name must start with flash_rt (put helper libraries under substrate/)")
		}
	}
	if len(files) == 0 {
		for _, suffix := range nativeSuffixes {
			if matches, _ := filepath.Glob(filepath.Join(nativeDir, "substrate", "*"+suffix)); len(matches) > 0 {
				return errors
			}
		}
		return append(errors, rel+"/ has no native artifacts (.so/.pyd)")
	}
	return errors
}

func quote(s string) string { return "'" + s + "'" }

const probeScript = `import importlib.util, os, sys
from pathlib import Path
path = sys.argv[1]
module_name = sys.argv[2]
if os.name == "nt":
    parent = str(Path(path).resolve().parent)
    for d in (parent, os.path.join(parent, "substrate")):
        if os.path.isdir(d):
            os.add_dll_directory(d)
spec = importlib.util.spec_from_file_location(module_name, path)
if spec is None or spec.loader is None:
    raise SystemExit("cannot create extension spec")
try:
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
except (ImportError, OSError) as exc:
    msg = str(exc)
    if "Python version mismatch" in msg or "interpreter version is incompatible" in msg:
        print(msg, file=sys.stderr)
        raise SystemExit(2)
    lower = msg.lower()
    if "not a valid win32 application" in lower or ("%1" in lower and "win32" in lower):
        print(msg, file=sys.stderr)
        raise SystemExit(1)
    if not any(k in lower for k in ("libcublas", "libcudart", "libcuda", "cudart64_", "cublas64_", "cublaslt64_", "dll load failed", "cannot open shared object")):
        print(msg, file=sys.stderr)
        raise SystemExit(1)
`

// ProbeRuntimeABI load-tests every host-compatible native extension against
// the Python ABI declared by its runtime cell. pythonFor returns an interpreter
// path for a 3-digit minor (e.g. "310"). Filename tags are not consulted.
func ProbeRuntimeABI(root string, runtimeMap map[string]string, pythonFor func(minor string) (string, bool)) []string {
	return probeRuntimeABI(root, runtimeMap, pythonFor, runtime.GOOS)
}

// probeRuntimeABI is ProbeRuntimeABI for explicit host OS facts.
func probeRuntimeABI(root string, runtimeMap map[string]string, pythonFor func(minor string) (string, bool), goos string) []string {
	var errors []string
	seen := map[string]bool{}
	keys := make([]string, 0, len(runtimeMap))
	for key := range runtimeMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, envKey := range keys {
		env, err := preflight.ParseEnvKey(envKey)
		if err != nil || env.PythonMinor == "" {
			continue
		}
		rel := strings.Trim(runtimeMap[envKey], "/")
		if rel == "" {
			continue
		}
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		lookedUp := false
		python, found := "", false
		for _, name := range soFiles(dir) {
			suffix := nativeSuffix(name)
			if (suffix == ".pyd" && goos != "windows") || (suffix == ".so" && goos == "windows") {
				continue
			}
			if !lookedUp {
				python, found = pythonFor(env.PythonMinor)
				lookedUp = true
			}
			if !found {
				errors = append(errors, name+": no Python 3."+env.PythonMinor[1:]+" interpreter found to verify (set FLASHCLI_PY"+env.PythonMinor+"_BIN)")
				continue
			}
			if err := runProbe(python, filepath.Join(dir, name), LogicalModuleName(name)); err != nil {
				errors = append(errors, name+": "+err.Error())
			}
		}
	}
	sort.Strings(errors)
	return errors
}

func runProbe(python, so, moduleName string) error {
	cmd := exec.Command(python, "-c", probeScript, so, moduleName)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	text := string(out)
	if strings.Contains(text, "Python version mismatch") || strings.Contains(text, "interpreter version is incompatible") {
		return fmt.Errorf("Python ABI does not match runtime environment: %s", firstLine(text))
	}
	if strings.Contains(text, "GLIBCXX_") || strings.Contains(text, "GLIBC_") || strings.Contains(text, "CXXABI_") {
		return fmt.Errorf("host ABI too old: %s", firstLine(text))
	}
	// CUDA runtime / generic load failures are environment issues, not bundle errors.
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"libcublas", "libcudart", "libcuda",
		"libamdhip64", "libhsa-runtime64", "libhipblas", "libamd_comgr", "librocblas",
		"cannot open shared object",
	} {
		if strings.Contains(lower, marker) {
			return nil
		}
	}
	if strings.Contains(text, "invalid ELF") || strings.Contains(text, "not an ELF") || strings.Contains(text, "Exec format error") {
		return fmt.Errorf("invalid ELF: %s", firstLine(text))
	}
	return fmt.Errorf("failed to load extension: %s", firstLine(text))
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
