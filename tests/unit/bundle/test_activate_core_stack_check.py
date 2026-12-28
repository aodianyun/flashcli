"""activate_bundle_core checks the Python stack once when it is satisfied."""

from __future__ import annotations

import json
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

import flashcli_bundle.activate_core as core


@pytest.fixture
def bundle(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> SimpleNamespace:
    monkeypatch.setenv("FLASHCLI_RUNTIME_ENV_KEY", "cpu-test")
    monkeypatch.setattr(core, "resolve_bundle_env_key", lambda b: "cpu-test")
    monkeypatch.setattr(core, "bundle_runtime_map", lambda b: {"cpu-test": ""})
    monkeypatch.setattr(core, "set_active_bundle", lambda b: None)
    monkeypatch.setattr(core, "check_bundle_python_abi", lambda b: None)
    monkeypatch.setattr(
        core, "bundle_torch_index", lambda b, env_key=None, gpu=None: "cpu"
    )
    monkeypatch.setattr(core, "ensure_bundle_importable", lambda b, gpu=None: None)
    return SimpleNamespace(bundle_root=tmp_path)


def _activate(
    bundle: SimpleNamespace, results: list[bool], *, force_python: bool = False
) -> dict[str, int]:
    calls = {"check": 0, "install": 0, "repair": 0}
    answers = iter(results)

    def satisfied(**_: object) -> bool:
        calls["check"] += 1
        return next(answers)

    def install(**_: object) -> None:
        calls["install"] += 1

    def repair(**_: object) -> None:
        calls["repair"] += 1

    core.activate_bundle_core(
        bundle,  # type: ignore[arg-type]
        runtime_id="rt",
        quiet=True,
        force_python=force_python,
        venv_python=lambda rid: Path(sys.executable),
        bundle_python_stack_satisfied=satisfied,
        ensure_runtime_python_stack=install,
        repair_bundle_python_stack=repair,
    )
    return calls


def test_satisfied_stack_is_checked_once(bundle: SimpleNamespace) -> None:
    assert _activate(bundle, [True]) == {"check": 1, "install": 0, "repair": 0}


def test_unsatisfied_stack_installs_then_verifies(bundle: SimpleNamespace) -> None:
    assert _activate(bundle, [False, True]) == {"check": 2, "install": 1, "repair": 0}


def test_failed_install_is_repaired(bundle: SimpleNamespace) -> None:
    assert _activate(bundle, [False, False]) == {"check": 2, "install": 1, "repair": 1}


def test_force_python_installs_and_rechecks(bundle: SimpleNamespace) -> None:
    assert _activate(bundle, [True, True], force_python=True) == {
        "check": 2,
        "install": 1,
        "repair": 0,
    }


def test_venv_purelib_caches_found_directory(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    import subprocess

    from flashcli_bundle.runtime import requirements_spec as rs

    site = tmp_path / "site-packages"
    site.mkdir()
    runs: list[list[str]] = []

    def fake_run(argv: list[str], **_: object) -> SimpleNamespace:
        runs.append(argv)
        return SimpleNamespace(returncode=0, stdout=json.dumps(str(site)) + "\n")

    monkeypatch.setattr(rs, "_PURELIB_CACHE", {})
    monkeypatch.setattr(subprocess, "run", fake_run)
    py = tmp_path / "python"
    assert rs.venv_purelib(py) == site
    assert rs.venv_purelib(py) == site
    assert len(runs) == 1


def test_venv_purelib_does_not_cache_a_miss(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    import subprocess

    from flashcli_bundle.runtime import requirements_spec as rs

    site = tmp_path / "site-packages"
    runs: list[list[str]] = []

    def fake_run(argv: list[str], **_: object) -> SimpleNamespace:
        runs.append(argv)
        return SimpleNamespace(returncode=0, stdout=json.dumps(str(site)) + "\n")

    monkeypatch.setattr(rs, "_PURELIB_CACHE", {})
    monkeypatch.setattr(subprocess, "run", fake_run)
    py = tmp_path / "python"
    assert rs.venv_purelib(py) is None
    site.mkdir()
    assert rs.venv_purelib(py) == site
    assert len(runs) == 2

    # A cached directory that disappears is probed again instead of returned.
    site.rmdir()
    assert rs.venv_purelib(py) is None
    assert len(runs) == 3
