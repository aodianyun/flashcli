"""Runtime stack installation accepts complete native wheels; unit profile."""

from __future__ import annotations

import json
import subprocess
import sys
from pathlib import Path

import pytest

from flashcli_bundle.infer import deps
from flashcli_bundle.runtime.requirements_spec import requirement_installed
from support.venvs import venv_python
from support.wheels import build_py3_none_any_wheel


def test_ensure_runtime_stack_accepts_installed_abi_none_native_wheel(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Exercise the reported post-pip decision through the installer entry point."""
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    python = venv_python(venv)

    name = "native-runtime-fixture"
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name=name,
        version="2026.1.1",
        data_files={"Library/bin/sycl9.dll": b"sycl runtime"},
    )
    bundle_root = tmp_path / "bundle"
    bundle_root.mkdir()
    requirement = f"{name} @ {wheel.as_uri()}"
    (bundle_root / "flashcli-bundle.json").write_text(
        json.dumps(
            {
                "python_dependencies": {
                    "torch": False,
                    "pip": [requirement],
                }
            }
        ),
        encoding="utf-8",
    )

    # The flashcli-bundle protocol bootstrap is host-managed and unrelated to
    # the install/verify decision under test; the target venv starts empty.
    monkeypatch.setattr(deps, "ensure_flashcli_bundle_in_venv", lambda **_: None)

    deps.ensure_runtime_python_stack(
        bundle_root=bundle_root,
        torch_index="cpu",
        python=python,
        quiet=True,
    )

    assert requirement_installed(f"{name}==2026.1.1", python=python)
