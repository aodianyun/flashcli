"""Prepared Python environments must load real code from the current checkout; unit profile."""

from __future__ import annotations

import importlib.util
import json
import subprocess
import sys
from pathlib import Path

from support.paths import ROOT
from support.wheels import build_py3_none_any_wheel


def _load(name: str, script: str):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / script)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


def _site_packages(python: Path) -> Path:
    return Path(
        json.loads(
            subprocess.check_output(
                [
                    str(python),
                    "-I",
                    "-c",
                    "import json, sysconfig; print(json.dumps(sysconfig.get_path('purelib')))",
                ],
                text=True,
            ).strip()
        )
    )


def test_probe_accepts_editable_package_from_current_checkout() -> None:
    environment = _load("flashcli_probe_current_checkout", "test_environment.py")
    result = environment.probe_python_environment(
        Path(sys.executable), ("flashcli_bundle",), repository_root=ROOT
    )
    assert result.ok, result.detail
    assert result.source_ok is True


def test_probe_accepts_archived_source_in_materialized_checkout(tmp_path: Path) -> None:
    environment = _load("flashcli_probe_materialized_checkout", "test_environment.py")
    root = tmp_path / "materialized"
    module = root / "flashcli-bundle" / "src" / "flashcli_bundle" / "__init__.py"
    module.parent.mkdir(parents=True)
    module.write_text("VALUE = 'archived'\n", encoding="utf-8")
    (root / ".flashcli-materialized-source.json").write_text("{}\n", encoding="utf-8")

    result = environment.probe_python_environment(
        Path(sys.executable), ("flashcli_bundle",), repository_root=root
    )
    assert result.ok, result.detail
    assert result.source_ok is True
    assert Path(result.imported_source).resolve() == module.resolve()


def test_probe_detects_nul_corrupted_installed_module_and_stale_source(
    tmp_path: Path,
) -> None:
    environment = _load("flashcli_probe_environment", "test_environment.py")
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    python = environment.environment_python(venv)
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="flashcli-bundle",
        version="0.0.1",
        site_files={"flashcli_bundle/__init__.py": b"VALUE = 'healthy'\n"},
    )
    subprocess.run(
        [str(python), "-m", "pip", "install", "--no-deps", "--no-index", str(wheel)],
        check=True,
        capture_output=True,
        text=True,
        timeout=120,
    )

    stale = environment.probe_python_environment(
        python, ("flashcli_bundle",), repository_root=tmp_path / "expected-checkout"
    )
    assert not stale.ok
    assert stale.source_ok is False
    assert "expected editable source" in stale.detail

    module = _site_packages(python) / "flashcli_bundle" / "__init__.py"
    module.write_bytes(b"\0" * module.stat().st_size)
    materialized = tmp_path / "materialized"
    materialized.mkdir()
    (materialized / ".flashcli-materialized-source.json").write_text(
        "{}\n", encoding="utf-8"
    )
    corrupted = environment.probe_python_environment(
        python, ("flashcli_bundle",), repository_root=materialized
    )
    assert corrupted.interpreter_ok
    assert not corrupted.ok
    assert any(name == "flashcli_bundle" for name, _reason in corrupted.import_errors)
    assert "SyntaxError" in corrupted.detail or "null bytes" in corrupted.detail


def test_prepare_reports_corruption_without_rebuilding_until_explicit_recreate(
    tmp_path: Path, monkeypatch
) -> None:
    prepare = _load("flashcli_probe_prepare", "test_env_prepare.py")
    environment = _load("flashcli_probe_environment_rebuild", "test_environment.py")
    monkeypatch.setenv("FLASHCLI_TEST_ENV", str(tmp_path / "test-env"))
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="probe-fixture",
        version="1.0.0",
        site_files={"probe_fixture/__init__.py": b"VALUE = 'healthy'\n"},
    )
    modules = ("probe_fixture",)
    target, action = prepare.prepare_python_test_environment(
        recreate=False, spec=str(wheel), modules=modules
    )
    assert action == "prepared"
    assert environment.probe_python_environment(target, modules).ok

    module = _site_packages(target) / "probe_fixture" / "__init__.py"
    module.write_bytes(b"\0" * module.stat().st_size)
    assert not environment.probe_python_environment(target, modules).ok

    try:
        prepare.prepare_python_test_environment(
            recreate=False, spec=str(wheel), modules=modules
        )
    except RuntimeError as exc:
        assert "never rebuilt automatically" in str(exc)
    else:
        raise AssertionError("corrupted environment must not be rebuilt automatically")
    assert not environment.probe_python_environment(target, modules).ok

    rebuilt, action = prepare.prepare_python_test_environment(
        recreate=True, spec=str(wheel), modules=modules
    )
    assert action == "prepared"
    assert rebuilt.is_file()
    assert environment.probe_python_environment(rebuilt, modules).ok


def test_probe_reports_version_below_requirement_and_prepare_does_not_rebuild(
    tmp_path: Path, monkeypatch
) -> None:
    prepare = _load("flashcli_probe_prepare_version", "test_env_prepare.py")
    environment = _load("flashcli_probe_environment_version", "test_environment.py")
    monkeypatch.setenv("FLASHCLI_TEST_ENV", str(tmp_path / "test-env"))
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="probe-fixture",
        version="1.0.0",
        site_files={"probe_fixture/__init__.py": b"VALUE = 'healthy'\n"},
    )
    modules = ("probe_fixture",)
    required = {"probe-fixture": "2.0.0"}
    target, action = prepare.prepare_python_test_environment(
        recreate=False, spec=str(wheel), modules=modules
    )
    assert action == "prepared"
    stale = environment.probe_python_environment(
        target, modules, minimum_versions=required
    )
    assert not stale.ok
    assert "older than required 2.0.0" in stale.detail
    assert "probe-fixture" in stale.missing

    try:
        prepare.prepare_python_test_environment(
            recreate=False,
            spec=str(wheel),
            modules=modules,
            minimum_versions=required,
        )
    except RuntimeError as exc:
        assert "never rebuilt automatically" in str(exc)
    else:
        raise AssertionError("version drift must not trigger an implicit rebuild")
    assert target.is_file()
    assert environment.probe_python_environment(target, modules).ok
