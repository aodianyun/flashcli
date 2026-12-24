from __future__ import annotations

import argparse
import importlib.util
import os
import subprocess
import sys
import threading
import time
import uuid
from pathlib import Path

from support.paths import ROOT


def _load(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


def test_only_windows_admin_profiles_delegate_to_elevated_worker() -> None:
    runner = _load("flashcli_test_runner_elevation", ROOT / "scripts" / "test.py")
    data = runner.load_data()

    def args(*profiles: str, **extra):
        values = dict(profiles=profiles, list=False, list_steps=False, check_env=False, timings=False,
                      stop_elevated=False, with_wsl=False, platform=None, module=[])
        values.update(extra)
        return argparse.Namespace(**values)

    assert runner.should_delegate_to_elevated_worker(args("gate"), data, "windows") is False
    assert runner.should_delegate_to_elevated_worker(args("pr"), data, "windows") is False
    assert runner.should_delegate_to_elevated_worker(args("install_smoke"), data, "windows") is True
    assert runner.should_delegate_to_elevated_worker(args("install_smoke", with_wsl=True), data, "windows") is True
    assert runner.should_delegate_to_elevated_worker(args("install_smoke", platform="linux"), data, "windows") is False
    assert runner.should_delegate_to_elevated_worker(args("install_smoke"), data, "linux") is False
    assert runner.should_delegate_to_elevated_worker(args("release"), data, "windows") is True
    assert runner.should_delegate_to_elevated_worker(args("release", platform="linux"), data, "windows") is False
    assert runner.should_delegate_to_elevated_worker(args("release", "gate"), data, "windows") is False
    assert runner.should_delegate_to_elevated_worker(args("install_smoke", check_env=True), data, "windows") is False
    assert runner.should_delegate_to_elevated_worker(args("install_smoke", list_steps=True), data, "windows") is False


def test_elevated_runner_accepts_only_test_profiles_or_selftest() -> None:
    text = (ROOT / "scripts" / "elevated_runner.py").read_text(encoding="utf-8")
    assert '"scripts" / "test.py"' in text or "scripts\\test.py" in text or "scripts/test.py" in text
    assert 'kind not in {"test", "selftest"}' in text
    assert "request.get(\"args\")" in text
    assert '"runas"' in text
    assert 'shell32.ShellExecuteW' in text
    assert "worker.json" in text
    assert "stop.flag" in text
    assert "FLASHCLI_ELEVATED_IDLE_MINUTES" in text
    assert "--stop-elevated" in (ROOT / "scripts" / "test.py").read_text(encoding="utf-8")
    assert "ctypes.windll" in text


def test_elevated_runner_state_is_per_checkout() -> None:
    helper = _load("flashcli_elevated_runner_test", ROOT / "scripts" / "elevated_runner.py")
    assert helper.STATE_DIR == ROOT / "dist" / "elevated-runner"
    assert helper.get_live_worker() is None or helper.get_live_worker().get("root") == str(ROOT)


def test_gate_plan_orders_go_compile_before_pytest() -> None:
    proc = subprocess.run(
        [sys.executable, str(ROOT / "scripts" / "test.py"), "gate", "--list-steps"],
        cwd=ROOT,
        capture_output=True,
        text=True,
        timeout=60,
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    names = [line.split("\t", 1)[0] for line in proc.stdout.splitlines() if "\t" in line]
    assert "go-compile" in names and "pytest" in names
    assert names.index("go-compile") < names.index("pytest")


def test_worker_queue_roundtrip_and_reuse(tmp_path, monkeypatch) -> None:
    helper = _load("flashcli_elevated_runner_queue", ROOT / "scripts" / "elevated_runner.py")
    assert "PATH" not in helper.WORKER_ENV_KEYS
    assert "PYTHONPATH" not in helper.WORKER_ENV_KEYS
    for attr, leaf in (
        ("STATE_DIR", ""),
        ("QUEUE_DIR", "queue"),
        ("RESPONSE_DIR", "responses"),
        ("LOG_DIR", "logs"),
        ("WORKER_FILE", "worker.json"),
        ("STOP_FILE", "stop.flag"),
        ("ERROR_FILE", "worker-error.log"),
        ("STATUS_FILE", "status.json"),
        ("LOCK_FILE", "worker.lock"),
        ("ENV_FILE", "worker-env.json"),
    ):
        value = tmp_path / leaf if leaf else tmp_path
        monkeypatch.setattr(helper, attr, value)
    monkeypatch.setattr(helper, "is_admin", lambda: True)
    thread = threading.Thread(
        target=helper._worker_loop, args=(1, False), daemon=True
    )
    thread.start()
    deadline = time.monotonic() + 5
    while helper.get_live_worker() is None and time.monotonic() < deadline:
        time.sleep(0.02)
    worker = helper.get_live_worker()
    assert worker and worker["pid"] == os.getpid()
    assert helper.submit(["--help"], kind="test", follow=False) == 0
    assert helper.STATUS_FILE.exists()
    status = helper._read_json(helper.STATUS_FILE)
    assert status and status["exit_code"] == 0 and status["handled_by_elevated_worker"] is True
    assert status["worker_pid"] == worker["pid"]
    escaped = f"../escape-{uuid.uuid4().hex}"
    helper._write_json_atomic(
        helper.QUEUE_DIR / f"request-{uuid.uuid4().hex}.json",
        {"id": escaped, "kind": "test", "args": ["--help"], "client_pid": 0},
    )
    helper._write_json_atomic(
        helper.QUEUE_DIR / f"request-{uuid.uuid4().hex}.json",
        {"id": uuid.uuid4().hex, "kind": "test", "args": ["--stop-elevated"], "client_pid": 0},
    )
    assert helper.submit(["--help"], kind="test", follow=False) == 0
    assert not list(tmp_path.glob("escape-*.log"))
    helper.STOP_FILE.write_text("{}", encoding="utf-8")
    thread.join(timeout=5)
    assert not thread.is_alive()
