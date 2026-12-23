"""Shared bundle activation core (protocol; pip/venv injected by host or infer)."""

from __future__ import annotations

import os
import sys
from collections.abc import Callable
from pathlib import Path

from flashcli_bundle.context import set_active_bundle
from flashcli_bundle.manifest import BundleManifest
from flashcli_bundle.manifest_ext import (
    bundle_torch_index,
    check_bundle_python_abi,
    bundle_runtime_map,
    resolve_bundle_env_key,
)
from flashcli_bundle.native import (
    ensure_bundle_importable,
    probe_native_python_abi,
    runtime_has_native_artifacts,
    verify_native_modules,
)
from flashcli_bundle.runtime_env import runtime_cuda_tag

VenvPythonFn = Callable[[str], Path]
StackSatisfiedFn = Callable[..., bool]
InstallStackFn = Callable[..., None]
RepairStackFn = Callable[..., None]


def activate_bundle_core(
    bundle: BundleManifest,
    *,
    runtime_id: str | None = None,
    install_python: bool = True,
    quiet: bool = False,
    force_python: bool = False,
    venv_python: VenvPythonFn,
    bundle_python_stack_satisfied: StackSatisfiedFn,
    ensure_runtime_python_stack: InstallStackFn,
    repair_bundle_python_stack: RepairStackFn,
) -> Path:
    """Put bundle on sys.path, install inference deps in bundle venv, preload native."""
    set_active_bundle(bundle)

    bundle_root = bundle.bundle_root.resolve()
    runtime_id = runtime_id or os.environ.get("FLASHCLI_RUNTIME_ID", "")

    env_key = resolve_bundle_env_key(bundle)
    runtime_rel = bundle_runtime_map(bundle).get(env_key, "")
    runtime_dir = (
        (bundle.bundle_root / runtime_rel).resolve() if runtime_rel else None
    )
    has_native = bool(runtime_dir and runtime_has_native_artifacts(runtime_dir))
    # The Go host already selected the runtime and, for CUDA (including symbolic
    # v4 cells), injected FLASHCLI_RUNTIME_CUDA_TAG. No GPU probe happens here.
    cuda_tag = runtime_cuda_tag(env_key)

    pip_python: Path | None = None
    if runtime_id:
        try:
            pip_python = venv_python(runtime_id)
        except FileNotFoundError:
            pip_python = None

    from flashcli_bundle.windows_runtime import ensure_windows_dll_dirs

    ensure_windows_dll_dirs(
        runtime_dir=runtime_dir,
        python=pip_python or Path(sys.executable),
    )

    # Before dlopen of native libraries: ensure CUDA userland for the artifact tag.
    if has_native and pip_python is not None and cuda_tag:
        from flashcli_bundle.cuda_userland import ensure_cuda_userland_for_bundle

        ensure_cuda_userland_for_bundle(
            bundle,
            python=pip_python,
            quiet=quiet,
            runtime_dir=runtime_dir,
        )

    if has_native:
        verify_native_modules(bundle)
    check_bundle_python_abi(bundle)
    if has_native:
        probe_native_python_abi(bundle)

    if install_python:
        torch_index = bundle_torch_index(bundle, env_key=env_key)
        satisfied = (
            pip_python is not None
            and bundle_python_stack_satisfied(
                bundle_root=bundle_root, python=pip_python
            )
        )
        # A satisfied stack is checked once: every check probes each
        # dependency in a subprocess (torch-index wheels import torch), so a
        # second pass only re-verifies what nothing has changed since.
        if force_python or not satisfied:
            if not quiet:
                print(
                    f"Installing bundle Python dependencies (torch/{torch_index}) ..."
                )
            ensure_runtime_python_stack(
                bundle_root=bundle_root,
                torch_index=torch_index,
                python=pip_python,
                quiet=quiet,
                force=force_python,
            )
            if pip_python and not bundle_python_stack_satisfied(
                bundle_root=bundle_root, python=pip_python
            ):
                if not quiet:
                    print("Retrying bundle dependency install ...")
                repair_bundle_python_stack(
                    bundle_root=bundle_root,
                    torch_index=torch_index,
                    python=pip_python,
                    quiet=quiet,
                )

    ensure_bundle_importable(bundle)
    return bundle_root


def resolve_torch_index_from_bundle() -> str | None:
    from flashcli_bundle.context import active_bundle as _active

    b = _active()
    if b is None:
        return None
    idx = bundle_torch_index(
        b, env_key=os.environ.get("FLASHCLI_RUNTIME_ENV_KEY", "").strip() or None
    )
    return idx if idx else None
