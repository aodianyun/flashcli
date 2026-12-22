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


def nvidia_windows_dll_dirs(purelib: Path) -> list[Path]:
    """Return Windows DLL directories provided by pip's nvidia packages.

    CUDA 12 per-component wheels use ``nvidia/<component>/bin``. CUDA 13
    consolidated wheels use ``nvidia/cu13/bin/x86_64`` on Windows.
    """
    nvidia = purelib / "nvidia"
    if not nvidia.is_dir():
        return []
    out: list[Path] = []
    for child in sorted(nvidia.iterdir()):
        if not child.is_dir():
            continue
        bin_dir = child / "bin"
        if bin_dir.is_dir():
            out.append(bin_dir)
            for arch_dir in sorted(bin_dir.iterdir()):
                if arch_dir.is_dir():
                    out.append(arch_dir)
        for name in ("lib", "lib64"):
            candidate = child / name
            if candidate.is_dir():
                out.append(candidate)
    return out


def candidate_dll_dirs(
    *,
    runtime_dir: Path | None = None,
    python: Path | None = None,
    extra: list[Path] | None = None,
    purelib: Path | None = None,
) -> list[Path]:
    candidates: list[Path] = []
    if extra:
        candidates.extend(Path(p) for p in extra)
    if runtime_dir is not None:
        candidates.extend([Path(runtime_dir), Path(runtime_dir) / "substrate"])
    if python is not None:
        py = Path(python)
        candidates.extend([py.parent, py.parent / "DLLs"])
    if purelib is None:
        try:
            import sysconfig

            purelib_raw = sysconfig.get_path("purelib")
            purelib = Path(purelib_raw) if purelib_raw else None
        except Exception:  # noqa: BLE001 - best-effort DLL discovery
            purelib = None
    if purelib is not None:
        candidates.append(purelib / "torch" / "lib")
        candidates.extend(nvidia_windows_dll_dirs(purelib))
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
