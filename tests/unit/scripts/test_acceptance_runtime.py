from __future__ import annotations

import importlib.util
import os
import subprocess
import sys
import time
from pathlib import Path

import pytest

from support.acceptance import run_cli
from support.paths import ROOT


def _windows_python_infer_module():
    path = ROOT / "tests" / "e2e" / "windows" / "test_python_infer.py"
    spec = importlib.util.spec_from_file_location("flashcli_windows_python_infer", path)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_windows_python_infer_uses_prepared_python_and_uv(tmp_path: Path) -> None:
    from support.capabilities import DEFAULT_PYPI_INDEX, prepared_uv_binary

    module = _windows_python_infer_module()
    env = module._cli_env(tmp_path)
    assert env["FLASHCLI_SETUP_PYTHON"] == sys.executable
    assert env["FLASHCLI_PY312_BIN"] == sys.executable
    prepared_uv = prepared_uv_binary()
    assert prepared_uv is not None
    assert env["FLASHCLI_UV_BIN"] == str(prepared_uv)
    assert env["PIP_INDEX_URL"] == env["UV_INDEX_URL"] == env["UV_DEFAULT_INDEX"]
    assert env["PIP_INDEX_URL"] == DEFAULT_PYPI_INDEX


def test_acceptance_fixtures_ignore_host_mirror_config(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from support.acceptance import build_cli_env
    from support.capabilities import prepared_uv_binary

    mirror = tmp_path / ".flashcli"
    mirror.mkdir()
    (mirror / "mirror.env").write_text(
        "FLASHCLI_USE_MIRROR=1\n"
        "PIP_INDEX_URL=https://stale.invalid/simple/\n"
        "UV_DEFAULT_INDEX=https://stale.invalid/simple/\n",
        encoding="utf-8",
    )
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.delenv("USERPROFILE", raising=False)
    home = tmp_path / "acceptance"
    (home / "home").mkdir(parents=True)
    cache = tmp_path / "cache"
    cache.mkdir()

    env = build_cli_env(home, cache)
    assert env["FLASHCLI_SETUP_PYTHON"] == sys.executable
    prepared_uv = prepared_uv_binary()
    assert prepared_uv is not None
    assert env["FLASHCLI_UV_BIN"] == str(prepared_uv)
    for key in (
        "PIP_INDEX_URL",
        "PIP_TRUSTED_HOST",
        "UV_INDEX_URL",
        "UV_DEFAULT_INDEX",
        "FLASHCLI_USE_MIRROR",
    ):
        assert key not in env

    module = _windows_python_infer_module()
    env = module._cli_env(tmp_path / "windows")
    assert env["PIP_INDEX_URL"] == "https://pypi.org/simple/"


def test_prepared_test_environment_installs_uv_for_acceptance() -> None:
    import test_environment

    assert "uv" in test_environment.TEST_EXTRAS_MODULES
    bundle_project = (ROOT / "flashcli-bundle" / "pyproject.toml").read_text(
        encoding="utf-8"
    )
    runtime, test_extra = bundle_project.split("test = [", 1)
    assert 'dependencies = []' in runtime
    assert '"uv>=0.14"' in test_extra


def test_run_cli_timeout_stops_descendant_process_tree(tmp_path: Path) -> None:
    heartbeat = tmp_path / "heartbeat.bin"
    grandchild = (
        "import sys,time\n"
        "from pathlib import Path\n"
        "target=Path(sys.argv[1])\n"
        "while True:\n"
        "    with target.open('ab') as handle:\n"
        "        handle.write(b'x')\n"
        "        handle.flush()\n"
        "    time.sleep(0.05)\n"
    )
    parent = (
        "import subprocess,sys,time\n"
        "subprocess.Popen([sys.executable,'-c',sys.argv[1],sys.argv[2]])\n"
        "time.sleep(60)\n"
    )
    started = time.monotonic()
    with pytest.raises(subprocess.TimeoutExpired):
        run_cli(
            Path(sys.executable),
            dict(os.environ),
            "-c",
            parent,
            grandchild,
            str(heartbeat),
            timeout=3,
        )
    assert time.monotonic() - started < 15
    assert heartbeat.is_file()
    before = heartbeat.stat().st_size
    assert before > 0
    time.sleep(0.6)
    assert heartbeat.stat().st_size == before
