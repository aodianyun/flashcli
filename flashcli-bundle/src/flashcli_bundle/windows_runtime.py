"""Windows DLL search-path registration for bundle native extensions."""

from __future__ import annotations

import os
import sys
from pathlib import Path

_DLL_HANDLES: list[object] = []


def _is_windows() -> bool:
    return os.name == "nt"


def _unique_existing_dirs(candidates: list[Path]) -> list[Path]:
    out: list[Path] = []
    seen: set[str] = set()
    for candidate in candidates:
        try:
            resolved = candidate.expanduser().resolve()
        except OSError:
            continue
        key = str(resolved).lower()
        if key in seen or not resolved.is_dir():
            continue
        seen.add(key)
        out.append(resolved)
    return out


def candidate_dll_dirs(
    *,
    runtime_dir: Path | None = None,
    python: Path | None = None,
    extra: list[Path] | None = None,
) -> list[Path]:
    candidates: list[Path] = []
    if extra:
        candidates.extend(Path(p) for p in extra)
    if runtime_dir is not None:
        candidates.extend([Path(runtime_dir), Path(runtime_dir) / "substrate"])
    if python is not None:
        py = Path(python)
        candidates.extend([py.parent, py.parent / "DLLs"])
    try:
        import sysconfig

        purelib_raw = sysconfig.get_path("purelib")
        if purelib_raw:
            purelib = Path(purelib_raw)
            candidates.append(purelib / "torch" / "lib")
            nvidia = purelib / "nvidia"
            if nvidia.is_dir():
                for child in sorted(nvidia.iterdir()):
                    if child.is_dir():
                        candidates.extend([child / "bin", child / "lib", child / "lib64"])
    except Exception:  # noqa: BLE001 - best-effort DLL discovery
        pass
    prefix = Path(sys.prefix)
    candidates.extend(
        [
            prefix / "Scripts",
            prefix / "DLLs",
            prefix / "Library" / "bin",
            Path(sys.executable).resolve().parent,
        ]
    )
    for env_key in ("CUDA_PATH",):
        raw = os.environ.get(env_key, "").strip()
        if raw:
            candidates.append(Path(raw) / "bin")
    return _unique_existing_dirs(candidates)


def register_dll_dirs(dirs: list[Path]) -> list[Path]:
    """Register directories with os.add_dll_directory, keeping handles alive."""
    if not _is_windows():
        return []
    registered: list[Path] = []
    for directory in dirs:
        try:
            handle = os.add_dll_directory(str(directory))
        except (AttributeError, OSError):
            continue
        _DLL_HANDLES.append(handle)
        registered.append(directory)
    return registered


def prepend_path(dirs: list[Path]) -> None:
    """Expose DLL directories to child processes via PATH (Windows only)."""
    if not _is_windows() or not dirs:
        return
    sep = os.pathsep
    existing = [p for p in os.environ.get("PATH", "").split(sep) if p]
    added = [str(d) for d in dirs if str(d) not in existing]
    if not added:
        return
    os.environ["PATH"] = sep.join(added + existing)


def ensure_windows_dll_dirs(
    *,
    runtime_dir: Path | None = None,
    python: Path | None = None,
    extra: list[Path] | None = None,
) -> list[Path]:
    """Register candidate DLL directories and expose them to child processes."""
    if not _is_windows():
        return []
    dirs = candidate_dll_dirs(runtime_dir=runtime_dir, python=python, extra=extra)
    register_dll_dirs(dirs)
    prepend_path(dirs)
    return dirs
