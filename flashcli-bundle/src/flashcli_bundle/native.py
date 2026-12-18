"""Load bundle native extension modules from ``runtime/<env-key>/``."""

from __future__ import annotations

import importlib.util
import os
import sys
from pathlib import Path
from typing import Any

from flashcli_bundle.manifest import (
    BundleManifest,
    bundle_python_abi,
    bundle_python_root,
    bundle_runtime_map,
)
from flashcli_bundle.manifest_ext import bundle_active_native_dir, resolve_bundle_env_key
from flashcli_bundle.native_naming import (
    NativeEnvironmentNotSupportedError,
    discover_native_module_bases,
    list_native_artifacts,
    logical_native_module_name,
    select_native_module_ranked,
)
from flashcli_bundle.runtime.detect import GpuInfo, detect_gpu_or_raise


def _so_basename_to_module_name(filename: str, *, env_key: str | None = None) -> str:
    return logical_native_module_name(filename, env_key=env_key)


def _extension_spec(path: Path, module_name: str, *, windows: bool | None = None) -> Any:
    """Build the import spec for a native extension.

    Windows Python only puts ``.pyd`` in ``EXTENSION_SUFFIXES``. Published
    FlashRT bundles may keep the cross-platform ``.so`` filename for the same
    PE image, so on Windows both suffixes must go through ExtensionFileLoader.
    """
    if windows is None:
        windows = os.name == "nt"
    if windows or path.suffix.lower() == ".pyd":
        try:
            from importlib.machinery import ExtensionFileLoader

            loader = ExtensionFileLoader(module_name, str(path))
            spec = importlib.util.spec_from_file_location(
                module_name, str(path), loader=loader
            )
            if spec is not None and spec.loader is not None:
                return spec
        except Exception:  # noqa: BLE001 - fall back to suffix-based loader
            pass
    return importlib.util.spec_from_file_location(module_name, path)


def _load_extension_from_path(path: Path, module_name: str) -> Any:
    path = path.resolve()
    if os.name == "nt":
        from flashcli_bundle.windows_runtime import ensure_windows_dll_dirs

        ensure_windows_dll_dirs(extra=[path.parent, path.parent / "substrate"])
    spec = _extension_spec(path, module_name)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"Cannot load native module from {path}")
    try:
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod
    except ImportError as exc:
        msg = str(exc)
        if "Python version mismatch" in msg or "interpreter version is incompatible" in msg:
            import sys as _sys

            raise RuntimeError(
                f"Failed to load native module {path.name}: {exc}\n"
                f"  Current interpreter: Python {_sys.version_info.major}."
                f"{_sys.version_info.minor} ({_sys.executable})\n"
                "  Native modules must load in the bundle venv matching python_abi."
            ) from exc
        if "GLIBCXX_" in msg or "GLIBC_" in msg or "CXXABI_" in msg:
            from flashcli_bundle.native_host_abi import host_abi_fix_hints

            raise RuntimeError(
                f"Failed to load native module {path.name}: {exc}\n"
                "  Host glibc/libstdc++ is older than the selected runtime .so requires "
                "(read from the artifact; not configured in flashcli-bundle.json).\n"
                f"{host_abi_fix_hints()}"
            ) from exc
        if (
            "libcublas" in msg
            or "libcudart" in msg
            or "libcuda" in msg
            or "cudart64_" in msg.lower()
            or "cublas64_" in msg.lower()
            or "cublaslt64_" in msg.lower()
            or "dll load failed" in msg.lower()
            or "cuda" in msg.lower()
        ):
            if os.name == "nt":
                raise RuntimeError(
                    f"Failed to load native module {path.name}: {exc}\n"
                    "  Windows needs CUDA runtime DLLs matching the artifact CUDA tag.\n"
                    "  Put the matching CUDA DLLs in the runtime cell (recommended), install "
                    "a matching CUDA Toolkit and set CUDA_PATH, or reinstall the bundle venv "
                    "with matching torch/CUDA wheels.\n"
                    "  Or set FLASHCLI_CUDA_TAG to pick another native build."
                ) from exc
            raise RuntimeError(
                f"Failed to load native module {path.name}: {exc}\n"
                "  Install CUDA libs matching the artifact (cu124 → CUDA 12.x, cu130 → CUDA 13.x).\n"
                "  ``flashcli pull`` / activate normally auto-install nvidia-cublas into the "
                "bundle venv; if that was skipped, run pull again or:\n"
                "    <bundle-venv>/bin/pip install 'nvidia-cublas>=13' 'nvidia-cuda-runtime>=13'\n"
                "  Or install the system CUDA toolkit and set LD_LIBRARY_PATH.\n"
                "  Or set FLASHCLI_CUDA_TAG to pick another native build."
            ) from exc
        raise


def _cuda_runtime_load_error(exc: BaseException) -> bool:
    msg = str(exc).lower()
    return any(
        token in msg
        for token in (
            "libcublas", "libcudart", "libcuda", "cannot open shared object",
            "cudart64_", "cublas64_", "cublaslt64_", "dll load failed",
        )
    )


def _select_loadable_module(
    native_dir: Path,
    module_base: str,
    gpu: GpuInfo,
    *,
    python_minor: str,
    env_key: str,
) -> Path | None:
    ranked = select_native_module_ranked(
        native_dir,
        module_base,
        gpu,
        allowed_sm=None,
        python_minor=python_minor,
        env_key=env_key,
    )
    if not ranked:
        return None
    last_exc: BaseException | None = None
    for candidate in ranked:
        try:
            _probe_so_file(candidate, env_key=env_key, python_minor=python_minor)
            return candidate
        except (ImportError, RuntimeError) as exc:
            last_exc = exc
            if not _cuda_runtime_load_error(exc):
                raise
    if last_exc is not None:
        raise last_exc
    return None


def _resolve_host_native_paths(
    bundle: BundleManifest,
    gpu: GpuInfo,
) -> dict[str, Path]:
    """Pick native modules for this host from ``runtime/<env-key>/``."""
    env_key = resolve_bundle_env_key(bundle, gpu=gpu)
    native_dir = bundle_active_native_dir(bundle, gpu=gpu, env_key=env_key)
    shared = native_dir.name.strip() != env_key
    present = discover_native_module_bases(native_dir, env_key="" if shared else env_key)
    if not native_dir.is_dir() or not present:
        raise NativeEnvironmentNotSupportedError(
            module_base="native",
            wanted=env_key,
            lib_dir=native_dir,
            available=[],
            gpu=gpu,
        )

    python_minor = bundle_python_abi(bundle)
    paths: dict[str, Path] = {}
    for module_base in present:
        if shared:
            arts = list_native_artifacts(native_dir, env_key="").get(module_base, [])
            selected = arts[0][1] if arts else None
            if selected is not None:
                _probe_so_file(selected, env_key=None, python_minor=python_minor)
        else:
            selected = _select_loadable_module(
                native_dir,
                module_base,
                gpu,
                python_minor=python_minor,
                env_key=env_key,
            )
        if selected is not None:
            paths[module_base] = selected

    if not paths:
        raise NativeEnvironmentNotSupportedError(
            module_base=present[0],
            wanted=env_key,
            lib_dir=native_dir,
            available=[],
            gpu=gpu,
        )
    return paths


def _attach_native_module(name: str, mod: Any) -> None:
    sys.modules[name] = mod
    flash_rt_pkg = sys.modules.get("flash_rt")
    if flash_rt_pkg is not None:
        setattr(flash_rt_pkg, name, mod)
    sys.modules[f"flash_rt.{name}"] = mod


def _refresh_flash_rt_kernel_bindings() -> None:
    """Re-bind kernel modules cached at import time in bundle ``flash_rt.api``."""
    fvk = sys.modules.get("flash_rt_kernels")
    fvo = sys.modules.get("flash_rt_omnivoice")
    if fvk is None and fvo is None:
        return

    for mod_name in ("flash_rt.api", "flash_rt.models.omnivoice.pipeline_rtx"):
        mod = sys.modules.get(mod_name)
        if mod is None:
            continue
        if fvk is not None and getattr(mod, "_fvk", None) is None:
            mod._fvk = fvk
        if fvo is not None and getattr(mod, "_fvo", None) is None:
            mod._fvo = fvo
        if hasattr(mod, "_has_cfg_kernel"):
            resolved_fvo = getattr(mod, "_fvo", None)
            mod._has_cfg_kernel = resolved_fvo is not None and hasattr(
                resolved_fvo, "omnivoice_cfg_logsoftmax_bf16"
            )


def _register_from_paths(paths: dict[str, Path]) -> list[str]:
    import importlib

    # Load pybind extensions before ``import flash_rt``. Bundle ``flash_rt/__init__.py``
    # often imports ``flash_rt.api``, which caches kernel handles at module import time.
    loaded: list[str] = []
    modules: dict[str, Any] = {}
    for name, path in paths.items():
        mod = _load_extension_from_path(path, name)
        modules[name] = mod
        loaded.append(name)

    for name, mod in modules.items():
        _attach_native_module(name, mod)

    if "flash_rt" not in sys.modules:
        try:
            importlib.import_module("flash_rt")
        except ImportError:
            pass
        for name, mod in modules.items():
            _attach_native_module(name, mod)

    _refresh_flash_rt_kernel_bindings()
    return loaded


def register_native_modules(
    bundle: BundleManifest,
    *,
    gpu: GpuInfo | None = None,
) -> list[str]:
    gpu = gpu or detect_gpu_or_raise()
    return _register_from_paths(_resolve_host_native_paths(bundle, gpu))


def verify_native_modules(bundle: BundleManifest, *, gpu: GpuInfo | None = None) -> None:
    gpu = gpu or detect_gpu_or_raise()
    _resolve_host_native_paths(bundle, gpu)


def _probe_so_file(
    path: Path,
    *,
    env_key: str | None = None,
    python_minor: str | None = None,
) -> None:
    if python_minor is None and env_key:
        try:
            from flashcli_bundle.runtime_env import parse_variant_key

            python_minor = parse_variant_key(env_key).python_minor
        except ValueError:
            python_minor = None

    from flashcli_bundle.runtime_env import host_python_minor

    if python_minor and host_python_minor() != python_minor:
        from flashcli_bundle.native_validate import probe_native_so_abi

        err = probe_native_so_abi(path, python_minor=python_minor)
        if err:
            raise RuntimeError(
                f"Failed to load native module {path.name}: {err}\n"
                f"  Set FLASHCLI_PY{python_minor}_BIN to Python "
                f"3.{python_minor[1:]} for host-side native probes."
            )
        return

    name = _so_basename_to_module_name(path.name, env_key=env_key)
    _load_extension_from_path(path, name)
    for key in (name, f"flash_rt.{name}"):
        sys.modules.pop(key, None)


def probe_native_python_abi(bundle: BundleManifest, *, gpu: GpuInfo | None = None) -> None:
    gpu = gpu or detect_gpu_or_raise()
    env_key = resolve_bundle_env_key(bundle, gpu=gpu)
    native_dir = bundle_active_native_dir(bundle, gpu=gpu, env_key=env_key)
    shared = native_dir.name.strip() != env_key
    paths = _resolve_host_native_paths(bundle, gpu)
    for path in paths.values():
        _probe_so_file(path, env_key=None if shared else env_key)
        return


def runtime_has_native_artifacts(native_dir: Path) -> bool:
    """True when a runtime directory contains native libraries (.so/.pyd)."""
    if not native_dir.is_dir():
        return False
    for suffix in (".so", ".pyd"):
        if any(native_dir.glob("*" + suffix)):
            return True
    substrate = native_dir / "substrate"
    if substrate.is_dir():
        for suffix in (".so", ".pyd"):
            if any(substrate.glob("*" + suffix)):
                return True
    return False


def ensure_bundle_importable(bundle: BundleManifest, *, gpu: GpuInfo | None = None) -> None:
    py_str = str(bundle_python_root(bundle).resolve())
    if py_str not in sys.path:
        sys.path.insert(0, py_str)

    env_key = os.environ.get("FLASHCLI_RUNTIME_ENV_KEY", "").strip()
    runtime_map = bundle_runtime_map(bundle)
    rel = str(runtime_map.get(env_key, "")).strip() if env_key else ""
    runtime_dir: Path | None = None
    if rel:
        runtime_dir = (bundle.bundle_root / rel).resolve()
        # Append (not insert) so the bundle root keeps precedence and only
        # modules that are not otherwise importable resolve from the selected
        # environment directory. This keeps per-env flash_rt/ and helpers
        # importable without changing existing bundles or entry code.
        runtime_str = str(runtime_dir)
        if runtime_dir.is_dir() and runtime_str not in sys.path:
            sys.path.append(runtime_str)

    if env_key and not rel:
        # Pure-Python/CPU environment with no environment directory.
        _register_from_paths({})
        return
    if runtime_dir is not None and not runtime_has_native_artifacts(runtime_dir):
        # The runtime directory is a Python-only environment root: import
        # flash_rt if present, but do not require native artifacts.
        _register_from_paths({})
        return
    register_native_modules(bundle, gpu=gpu)
