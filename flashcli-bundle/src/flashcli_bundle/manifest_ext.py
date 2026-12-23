"""Parse flashcli-model-bundle manifests (format_version 3)."""

from __future__ import annotations

import os
import sys
from pathlib import Path
from typing import TYPE_CHECKING, Any

from flashcli_bundle.capabilities import (
    validate_serve_capabilities,
    validate_serve_concurrency,
)
from flashcli_bundle.manifest import (
    BUNDLE_FORMAT,
    BUNDLE_FORMAT_VERSION,
    BundleManifest,
    EntrySpec,
    bundle_format_version,
    bundle_python_abi,
    bundle_python_root,
    bundle_runtime_dir,
    bundle_runtime_map,
    bundle_runtime_matrix,
    load_bundle_manifest,
    load_bundle_manifest_data,
    require_v3,
)

if TYPE_CHECKING:
    from flashcli_bundle.native_validate import PythonForMinorFn
    from flashcli_bundle.runtime.detect import GpuInfo

__all__ = [
    "BUNDLE_FORMAT",
    "BUNDLE_FORMAT_VERSION",
    "BundleManifest",
    "EntrySpec",
    "bundle_format_version",
    "bundle_python_abi",
    "bundle_python_root",
    "bundle_runtime_dir",
    "bundle_runtime_map",
    "bundle_runtime_matrix",
    "load_bundle_manifest",
    "load_bundle_manifest_data",
    "require_v3",
    "bundle_torch_index",
    "resolve_bundle_env_key",
    "bundle_active_native_dir",
    "validate_bundle_layout",
    "check_bundle_python_abi",
]


def bundle_torch_index(
    bundle: BundleManifest,
    *,
    env_key: str | None = None,
    gpu: "GpuInfo | None" = None,
) -> str:
    """Select the torch wheel index for the host-selected runtime cell.

    Runtime selection is host-owned. A caller that already has explicit GPU
    metadata may pass ``gpu`` for standalone tooling, but this function never
    probes the host GPU itself.
    """
    from flashcli_bundle.runtime_env import runtime_cuda_tag
    from flashcli_bundle.runtime.detect import torch_index_for_cuda_tag
    from flashcli_bundle.runtime.requirements_spec import parse_torch_dependency

    py = bundle.raw.get("python_dependencies")
    idx = ""
    if isinstance(py, dict):
        _, idx = parse_torch_dependency(py.get("torch", "torch"))

    if idx and idx.lower() != "auto":
        return idx

    env_key = env_key or os.environ.get("FLASHCLI_RUNTIME_ENV_KEY", "").strip()
    if env_key:
        tag = runtime_cuda_tag(env_key)
        if tag:
            return torch_index_for_cuda_tag(tag)
        # ROCm/Level-Zero/CPU runtimes do not use CUDA wheel indexes. An
        # explicit torch index in python_dependencies was returned above.
        return "cpu"

    if gpu is not None:
        return gpu.recommended_torch_index
    raise RuntimeError(
        "FLASHCLI_RUNTIME_ENV_KEY or an explicit gpu is required: runtime "
        "selection is owned by the Go host (flashcli run/serve injects it)"
    )


def resolve_bundle_env_key(
    bundle: BundleManifest,
    *,
    gpu: "GpuInfo | None" = None,
) -> str:
    """Return the runtime cell selected by the Go host.

    Runtime selection is host-owned: Go preflight handles NVIDIA/AMD/Intel
    cells and v4 ``match`` fallbacks, then injects FLASHCLI_RUNTIME_ENV_KEY
    into the infer child. Re-running NVIDIA-only probing here would drift.
    ``gpu`` remains accepted for older callers but is intentionally unused.
    """
    runtime_map = bundle_runtime_map(bundle)
    override = os.environ.get("FLASHCLI_RUNTIME_ENV_KEY", "").strip()
    del gpu
    if not override:
        raise RuntimeError(
            "FLASHCLI_RUNTIME_ENV_KEY is required: runtime selection is owned by "
            "the Go host (flashcli run/serve injects it). Direct infer invocation "
            f"must set it to one of: {', '.join(bundle_runtime_matrix(bundle))}"
        )
    if override not in runtime_map:
        raise RuntimeError(
            f"FLASHCLI_RUNTIME_ENV_KEY={override!r} is not declared by bundle "
            f"{bundle.name!r}. Supported: {', '.join(bundle_runtime_matrix(bundle))}"
        )
    return override


def bundle_active_native_dir(
    bundle: BundleManifest,
    *,
    gpu: "GpuInfo | None" = None,
    env_key: str | None = None,
) -> Path:
    if env_key is None:
        env_key = resolve_bundle_env_key(bundle, gpu=gpu)
    return bundle_runtime_dir(bundle, env_key)


def _entry_module_path(bundle: BundleManifest, spec: EntrySpec) -> Path | None:
    parts = spec.module.split(".")
    if not parts:
        return None
    py_root = bundle_python_root(bundle)
    return py_root.joinpath(*parts[:-1], f"{parts[-1]}.py")


def validate_bundle_layout(
    bundle: BundleManifest,
    *,
    probe_abi: bool = False,
    env_key: str | None = None,
    python_for_minor: PythonForMinorFn | None = None,
) -> list[str]:
    errors: list[str] = []
    py_root = bundle_python_root(bundle)

    try:
        require_v3(bundle)
    except ValueError as exc:
        errors.append(str(exc))
        return errors

    if not isinstance(bundle.raw.get("python_dependencies"), dict):
        errors.append("flashcli-bundle.json missing python_dependencies")

    try:
        abi = bundle_python_abi(bundle)
        matrix = bundle_runtime_map(bundle)
        for cell, rel in matrix.items():
            if not str(rel).strip():
                continue
            if isinstance((bundle.raw.get("environments") or {}).get(cell), dict) and (bundle.raw.get("environments") or {}).get(cell, {}).get("match"):
                continue
            if not cell.endswith(f"-py{abi}"):
                errors.append(
                    f"runtime key {cell!r} does not match python_abi={abi!r}"
                )
    except ValueError as exc:
        errors.append(str(exc))

    try:
        bundle_runtime_map(bundle)
    except ValueError as exc:
        errors.append(str(exc))

    for cap, spec in (
        ("run", bundle.entry_run),
        ("serve", bundle.entry_serve),
    ):
        if spec is None or spec.kind != "python":
            continue
        entry_raw = (bundle.raw.get("entry") or {}).get(cap)
        if isinstance(entry_raw, dict):
            raw_mode = str(entry_raw.get("mode", "engine")).strip().lower() or "engine"
            if raw_mode not in ("engine", "script"):
                errors.append(
                    f"entry.{cap}.mode must be 'engine' or 'script', got {raw_mode!r}"
                )
        mod_path = _entry_module_path(bundle, spec)
        if mod_path is None or not mod_path.is_file():
            errors.append(
                f"entry.{cap} module file not found: {mod_path} "
                f"(module {spec.module!r} under {py_root})"
            )

    from flashcli_bundle.native_validate import validate_native_runtime
    from flashcli_bundle.runtime_cache_spec import validate_runtime_cache_spec
    from flashcli_bundle.weights_spec import validate_weights_spec
    from flashcli_bundle.manifest import (
        validate_bundle_execution,
        validate_bundle_protocol_version,
    )
    from flashcli_bundle.options import validate_bundle_options

    errors.extend(
        validate_native_runtime(
            bundle,
            probe_abi=probe_abi,
            env_key=env_key,
            python_for_minor=python_for_minor,
            allow_empty=True,
        )
    )
    errors.extend(validate_serve_capabilities(bundle.entry_serve, label="entry.serve"))
    errors.extend(validate_serve_concurrency(bundle.entry_serve, label="entry.serve"))
    errors.extend(validate_weights_spec(bundle))
    errors.extend(validate_runtime_cache_spec(bundle))
    errors.extend(validate_bundle_options(bundle))
    errors.extend(validate_bundle_protocol_version(bundle))
    errors.extend(validate_bundle_execution(bundle))

    if bundle.name == "groot_n17":
        vendor_meta = bundle.bundle_root / "gr00t" / "VENDOR.json"
        if not vendor_meta.is_file():
            errors.append(
                "missing vendored gr00t/ (run bundles/groot_n17/vendor_gr00t.sh or build.sh)"
            )

    return errors


def check_bundle_python_abi(bundle: BundleManifest) -> None:
    abi = bundle_python_abi(bundle)
    host = f"{sys.version_info.major}{sys.version_info.minor:02d}"
    if abi != host:
        major, minor = int(abi[0]), int(abi[1:])
        raise RuntimeError(
            f"Python ABI mismatch for bundle {bundle.name!r}: "
            f"interpreter is 3.{host[1:]} ({sys.executable}), "
            f"but bundle requires python_abi={abi!r} (Python 3.{minor}). "
            f"flashcli should re-exec into the bundle venv automatically; "
            f"if this persists, recreate the bundle runtime venv."
        )
