"""Non-CUDA runtimes selected by the host must not probe NVIDIA hardware."""

from __future__ import annotations

from pathlib import Path
from types import SimpleNamespace

import pytest

import flashcli_bundle.activate_core as core
from flashcli_bundle.runtime import detect

AMD_KEY = "gfx1151-rocm102-linux-x86_64-py312"


def test_activate_core_accepts_amd_env_without_nvidia_probe(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", AMD_KEY)
    seen: dict[str, object] = {}
    bundle = SimpleNamespace(
        name="demo",
        bundle_root=tmp_path,
        raw={
            "runtime": {AMD_KEY: f"runtime/{AMD_KEY}"},
            "python_abi": "312",
            "python_dependencies": {"torch": False, "pip": []},
        },
    )
    monkeypatch.setattr(core, "set_active_bundle", lambda b: None)
    monkeypatch.setattr(core, "runtime_has_native_artifacts", lambda d: True)
    monkeypatch.setattr(core, "check_bundle_python_abi", lambda b: None)
    monkeypatch.setattr(
        detect,
        "detect_gpu",
        lambda: (_ for _ in ()).throw(AssertionError("NVIDIA probe must not run")),
    )
    monkeypatch.setattr(
        detect,
        "detect_gpu_or_raise",
        lambda: (_ for _ in ()).throw(AssertionError("NVIDIA probe must not run")),
    )
    monkeypatch.setattr(
        core,
        "verify_native_modules",
        lambda b, gpu=None: seen.setdefault("verify_gpu", gpu),
    )
    monkeypatch.setattr(
        core,
        "probe_native_python_abi",
        lambda b, gpu=None: seen.setdefault("probe_gpu", gpu),
    )
    monkeypatch.setattr(
        core,
        "ensure_bundle_importable",
        lambda b, gpu=None: seen.setdefault("import_gpu", gpu),
    )

    result = core.activate_bundle_core(
        bundle,  # type: ignore[arg-type]
        runtime_id="rt",
        install_python=False,
        quiet=True,
        venv_python=lambda rid: Path("python"),
        bundle_python_stack_satisfied=lambda **_: True,
        ensure_runtime_python_stack=lambda **_: None,
        repair_bundle_python_stack=lambda **_: None,
    )
    assert result == tmp_path.resolve()
    assert seen == {"verify_gpu": None, "probe_gpu": None, "import_gpu": None}
