"""Validate ``runtime/<env-key>/`` native completeness and Python ABI vs filename tags."""

from __future__ import annotations

import os
import subprocess
import sys
from collections.abc import Callable
from pathlib import Path

from flashcli_bundle.manifest_ext import BundleManifest, bundle_runtime_map
from flashcli_bundle.native_naming import (
    NATIVE_SUFFIXES,
    ParsedNativeTag,
    discover_native_module_bases,
    list_native_artifacts,
    native_suffix,
    parse_native_tag_from_filename,
)
from flashcli_bundle.runtime_env import host_python_minor, parse_variant_key

PythonForMinorFn = Callable[[str], Path | None]

_ABI_MISMATCH_MARKERS = (
    "Python version mismatch",
    "interpreter version is incompatible",
    "Module use count",
    "undefined symbol: Py",
)
_CUDA_LOAD_MARKERS = (
    "libcublas", "libcudart", "libcuda", "cannot open shared object",
    "cudart64_", "cublas64_", "cublaslt64_", "dll load failed",
)
_HOST_ABI_MARKERS = ("GLIBCXX_", "GLIBC_", "CXXABI_")
_ELF_BAD_MARKERS = ("invalid ELF", "not an ELF", "Exec format error")

_PROBE_SCRIPT = """
import importlib.util
import os
import sys
from pathlib import Path

path = sys.argv[1]
if os.name == "nt":
    parent = Path(path).resolve().parent
    for d in (parent, parent / "substrate"):
        if d.is_dir():
            os.add_dll_directory(str(d))
spec = importlib.util.spec_from_file_location("flashcli_native_probe", path)
if spec is None or spec.loader is None:
    raise SystemExit("cannot create extension spec")
mod = importlib.util.module_from_spec(spec)
try:
    spec.loader.exec_module(mod)
except ImportError as exc:
    msg = str(exc)
    if "Python version mismatch" in msg or "interpreter version is incompatible" in msg:
        print(msg, file=sys.stderr)
        raise SystemExit(2) from exc
    raise SystemExit(0) from exc
"""


def _native_files(directory: Path) -> list[Path]:
    files: list[Path] = []
    seen: set[str] = set()
    for suffix in NATIVE_SUFFIXES:
        for path in directory.glob("*" + suffix):
            if path.is_file() and path.name not in seen:
                seen.add(path.name)
                files.append(path)
    return sorted(files, key=lambda p: p.name)


def _required_module_bases(
    _bundle: BundleManifest,
    native_dir: Path,
    *,
    env_key: str,
) -> tuple[str, ...]:
    """Modules declared by native ``.so``/``.pyd`` files under ``runtime/<env-key>/``."""
    return discover_native_module_bases(native_dir, env_key=env_key)


def _find_artifact(
    arts: dict[str, list[tuple[ParsedNativeTag, Path]]],
    module_base: str,
    cell: str,
) -> tuple[ParsedNativeTag, Path] | None:
    for parsed, path in arts.get(module_base, []):
        if parsed.catalog_key() == cell:
            return parsed, path
    return None


def _default_python_for_minor(py_minor: str) -> Path | None:
    """Infer-safe resolver: current interpreter or ``FLASHCLI_PY{minor}_BIN``."""
    if host_python_minor() == py_minor:
        return Path(sys.executable)
    override = os.environ.get(f"FLASHCLI_PY{py_minor}_BIN", "").strip()
    if override:
        p = Path(override).expanduser()
        if p.is_file() and (os.name == "nt" or os.access(p, os.X_OK)):
            return p.resolve()
    return None


def probe_native_so_abi(
    path: Path,
    *,
    python_minor: str,
    python_for_minor: PythonForMinorFn | None = None,
) -> str | None:
    """Return an error string if the .so cannot load under the tagged Python ABI."""
    resolve = python_for_minor or _default_python_for_minor
    py = resolve(python_minor)
    if py is None:
        return (
            f"no Python {python_minor[0]}.{python_minor[1:]} interpreter found to verify "
            f"{path.name} (set FLASHCLI_PY{python_minor}_BIN)"
        )
    try:
        proc = subprocess.run(
            [str(py), "-c", _PROBE_SCRIPT, str(path.resolve())],
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )
    except subprocess.TimeoutExpired:
        return f"timed out loading {path.name} with {py}"
    except OSError as exc:
        return f"cannot run {py}: {exc}"
    if proc.returncode == 0:
        return None
    if proc.returncode == 2:
        return (
            f"{path.name}: Python ABI does not match filename tag -py{python_minor} "
            f"(probe with {py}): {(proc.stderr or proc.stdout).strip()[:240]}"
        )
    kind = _classify_probe_failure(proc.stderr, proc.stdout)
    if kind == "abi_mismatch":
        return (
            f"{path.name}: Python ABI does not match filename tag -py{python_minor} "
            f"(probe with {py}): {(proc.stderr or proc.stdout).strip()[:240]}"
        )
    if kind == "host_abi":
        detail = (proc.stderr or proc.stdout).strip().replace("\n", " ")[:240]
        return f"{path.name}: host ABI too old (probe with {py}): {detail}"
    if kind in ("cuda_runtime", "load_failed"):
        return None
    detail = (proc.stderr or proc.stdout).strip().replace("\n", " ")[:240]
    return f"{path.name}: failed to load with {py} ({kind}): {detail}"


def _classify_probe_failure(stderr: str, stdout: str) -> str:
    combined = f"{stderr}\n{stdout}"
    lower = combined.lower()
    if any(m in combined for m in _ABI_MISMATCH_MARKERS):
        return "abi_mismatch"
    # Host libstdc++/glibc before CUDA markers (messages may mention both).
    if any(m in combined for m in _HOST_ABI_MARKERS):
        return "host_abi"
    if any(m.lower() in lower for m in _CUDA_LOAD_MARKERS):
        return "cuda_runtime"
    if any(m in combined for m in _ELF_BAD_MARKERS):
        return "invalid_elf"
    return "load_failed"


def _validate_runtime_cell(
    bundle: BundleManifest,
    env_key: str,
    native_dir: Path,
    *,
    allow_empty: bool = False,
) -> list[str]:
    rel = native_dir.relative_to(bundle.bundle_root)
    errors: list[str] = []
    if not native_dir.is_dir():
        return [f"missing {rel}/ for runtime {env_key!r}"]

    # A runtime directory is stateless. When the environment key and directory
    # name differ, the directory is shared by multiple environments and the
    # filename tag is informational only.
    shared = native_dir.name.strip() != env_key
    lookup_key = "" if shared else env_key
    arts = list_native_artifacts(native_dir, env_key=lookup_key)
    matched_modules: set[str] = set()
    try:
        os_name = parse_variant_key(env_key).os_name.lower()
    except ValueError:
        os_name = ""
    expected_suffix = ".pyd" if os_name == "windows" else ".so" if os_name in ("linux", "darwin") else ""

    for path in _native_files(native_dir):
        if expected_suffix and native_suffix(path.name) != expected_suffix:
            errors.append(
                f"{rel}/{path.name}: {env_key} requires {expected_suffix} native artifacts, "
                f"got {native_suffix(path.name)}"
            )
        parsed = parse_native_tag_from_filename(path.name, env_key=lookup_key)
        if parsed is None:
            errors.append(
                f"{rel}/{path.name}: unrecognized native artifact filename "
                "(expected a module_base prefix and build tag)"
            )
            continue
        matched_modules.add(parsed.module_base)

    if not matched_modules:
        if (native_dir / "substrate").is_dir() and _native_files(native_dir / "substrate"):
            return errors
        if allow_empty and not _native_files(native_dir):
            # A declared runtime directory may be a pure-Python environment
            # root; native artifacts are optional unless the entry uses them.
            return errors
        errors.append(f"{rel}/ has no recognized native artifacts (.so/.pyd)")
        return errors

    required = tuple(sorted(matched_modules))
    refs: list[tuple[str, ParsedNativeTag]] = []
    for mod in required:
        found = arts.get(mod, [])
        if not found:
            errors.append(f"missing {rel}/{mod}-*.so or *-*.pyd")
            continue
        refs.append((mod, found[0][0]))

    if len(refs) >= 2:
        _mod0, ref = refs[0]
        for mod, tag in refs[1:]:
            if tag.python_minor != ref.python_minor:
                errors.append(
                    f"{env_key}: inconsistent python_abi — {refs[0][0]} -py{ref.python_minor} "
                    f"vs {mod} -py{tag.python_minor}"
                )
            if tag.flashrt_abi != ref.flashrt_abi:
                errors.append(
                    f"{env_key}: inconsistent FlashRT ABI segment "
                    f"({refs[0][0]} {tag.flashrt_abi!r} vs {mod} {tag.flashrt_abi!r})"
                )

    return errors

def validate_native_runtime_matrix(
    bundle: BundleManifest,
    *,
    allow_empty: bool = False,
) -> list[str]:
    """Check each manifest runtime directory for native ``.so`` files.

    When ``allow_empty`` is true, directories with no native libraries are
    accepted as pure-Python environment roots.
    """
    try:
        runtime_map = bundle_runtime_map(bundle)
    except ValueError as exc:
        return [str(exc)]

    errors: list[str] = []
    for env_key, rel_path in runtime_map.items():
        if not str(rel_path).strip():
            continue
        native_dir = (bundle.bundle_root / rel_path.strip().lstrip("/")).resolve()
        errors.extend(
            _validate_runtime_cell(
                bundle, env_key, native_dir, allow_empty=allow_empty
            )
        )
    return errors


def validate_native_runtime_abi(
    bundle: BundleManifest,
    *,
    python_for_minor: PythonForMinorFn | None = None,
) -> list[str]:
    """Probe-load each tagged ``runtime/<env-key>/*.so`` with its filename Python ABI."""
    errors: list[str] = []
    try:
        runtime_map = bundle_runtime_map(bundle)
    except ValueError:
        return errors

    for env_key, rel_path in runtime_map.items():
        if not str(rel_path).strip():
            continue
        native_dir = (bundle.bundle_root / rel_path.strip().lstrip("/")).resolve()
        if not native_dir.is_dir():
            continue
        shared = native_dir.name.strip() != env_key
        lookup_key = "" if shared else env_key
        required = _required_module_bases(bundle, native_dir, env_key=lookup_key)
        arts = list_native_artifacts(native_dir, env_key=lookup_key)
        for mod in required:
            for parsed, path in arts.get(mod, []):
                err = probe_native_so_abi(
                    path,
                    python_minor=parsed.python_minor,
                    python_for_minor=python_for_minor,
                )
                if err:
                    errors.append(err)
    return errors


def validate_native_runtime(
    bundle: BundleManifest,
    *,
    probe_abi: bool = True,
    env_key: str | None = None,
    python_for_minor: PythonForMinorFn | None = None,
    allow_empty: bool = False,
) -> list[str]:
    if env_key is None:
        errors = validate_native_runtime_matrix(bundle, allow_empty=allow_empty)
        cells: list[tuple[str, Path]] = []
        try:
            for key, rel in bundle_runtime_map(bundle).items():
                cells.append(
                    (key, (bundle.bundle_root / rel.strip().lstrip("/")).resolve())
                )
        except ValueError:
            cells = []
    else:
        try:
            rel = bundle_runtime_map(bundle)[env_key]
        except (ValueError, KeyError):
            return validate_native_runtime_matrix(bundle, allow_empty=allow_empty)
        if not str(rel).strip():
            return []
        native_dir = (bundle.bundle_root / rel.strip().lstrip("/")).resolve()
        errors = _validate_runtime_cell(
            bundle, env_key, native_dir, allow_empty=allow_empty
        )
        cells = [(env_key, native_dir)]

    if probe_abi:
        for key, native_dir in cells:
            if not native_dir.is_dir():
                continue
            required = _required_module_bases(bundle, native_dir, env_key=key)
            arts = list_native_artifacts(native_dir, env_key=key)
            for mod in required:
                for parsed, path in arts.get(mod, []):
                    err = probe_native_so_abi(
                        path,
                        python_minor=parsed.python_minor,
                        python_for_minor=python_for_minor,
                    )
                    if err:
                        errors.append(err)
    return errors
