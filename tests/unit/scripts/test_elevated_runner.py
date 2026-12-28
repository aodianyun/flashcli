from __future__ import annotations

import hashlib
import importlib.util
import json
import os
import socket
import subprocess
import sys
import threading
import time
from pathlib import Path

import pytest

from support.paths import ROOT


def _load(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


def _broker(name: str = "flashcli_elevated_runner_test"):
    scripts = str(ROOT / "scripts")
    if scripts not in sys.path:
        sys.path.insert(0, scripts)
    return _load(name, ROOT / "scripts" / "elevated_runner.py")


def _materialized_fixture(tmp_path: Path) -> Path:
    source = tmp_path / "source"
    files = {
        "tests/release/windows_package.ps1": "param([switch]$InstallSmoke)\n",
        "tests/release/cli_install_smoke_windows.ps1": "param()\n",
        "tests/release/windows-vm/scripts/New-VMCheckpoint.ps1": "param([string]$VMName,[string]$Name,[switch]$Replace)\n",
        "tests/release/windows-vm/scripts/Restore-VMCheckpoint.ps1": "param([string]$VMName,[string]$Name,[switch]$NoStart)\n",
        "tests/release/windows-vm/scripts/run-acceptance.ps1": "param([string]$Scenario)\n",
        "tests/release/windows-vm/scripts/run-installer-smoke.ps1": "param([string]$VMName)\n",
        "tests/release/windows-vm/scripts/Get-VMStatus.ps1": "param([string]$VMName,[string]$NativeCheckpoint,[string]$WslCheckpoint)\n",
        "tests/release/windows-vm/scripts/Find-CleanVMs.ps1": "param([string]$NativeCheckpoint,[string]$WslCheckpoint)\n",
    }
    records = []
    for rel, text in files.items():
        target = source / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        data = text.encode("utf-8")
        target.write_bytes(data)
        records.append(
            {
                "path": rel,
                "kind": "file",
                "size": len(data),
                "sha256": hashlib.sha256(data).hexdigest(),
                "executable": False,
            }
        )
    manifest_path = ROOT / ".flashcli-materialized-source.json"
    if manifest_path.is_file():
        materialized = json.loads(manifest_path.read_text(encoding="utf-8"))
        commit = str(materialized["commit"])
        tree = str(materialized["git_tree"])
    else:
        tree = subprocess.run(
            ["git", "-C", str(ROOT), "rev-parse", "HEAD^{tree}"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()
        commit = subprocess.run(
            ["git", "-C", str(ROOT), "rev-parse", "HEAD"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()
    records.sort(key=lambda item: item["path"])
    manifest = {
        "schema": 1,
        "commit": commit,
        "git_tree": tree,
        "clean": True,
        "materialization": "git-archive",
        "files": records,
    }
    (source / ".flashcli-materialized-source.json").write_text(
        json.dumps(manifest), encoding="utf-8"
    )
    return source


def _configure_broker(helper, tmp_path: Path, monkeypatch) -> None:
    state = tmp_path / "state"
    monkeypatch.setattr(helper, "STATE_DIR", state)
    monkeypatch.setattr(helper, "LOG_DIR", state / "logs")
    monkeypatch.setattr(helper, "BROKER_FILE", state / "broker.json")
    monkeypatch.setattr(helper, "TOKEN_FILE", state / "broker.token")
    monkeypatch.setattr(helper, "STOP_FILE", state / "stop.flag")
    monkeypatch.setattr(helper, "ERROR_FILE", state / "worker-error.log")
    monkeypatch.setattr(helper, "STATUS_FILE", state / "status.json")
    monkeypatch.setattr(helper, "LOCK_FILE", state / "worker.lock")
    monkeypatch.setattr(helper, "ENV_FILE", state / "worker-env.json")
    state.mkdir(parents=True, exist_ok=True)


def _one_exchange(helper, token: bytes, envelope: dict) -> dict:
    server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    server.bind(("127.0.0.1", 0))
    server.listen(1)
    port = server.getsockname()[1]

    def serve() -> None:
        conn, _ = server.accept()
        helper._handle_connection(conn, token)

    thread = threading.Thread(target=serve, daemon=True)
    thread.start()
    sock = socket.create_connection(("127.0.0.1", port), timeout=120)
    try:
        helper._send_frame(sock, {"version": helper.PROTOCOL_VERSION, "token": token.hex(), **envelope})
        response = helper._recv_frame(sock)
    finally:
        sock.close()
        thread.join(timeout=120)
        server.close()
    return response


def test_admin_requirement_is_declared_on_only_the_two_windows_steps() -> None:
    profiles = json.loads((ROOT / "tests" / "profiles.json").read_text(encoding="utf-8"))["profiles"]
    admin_steps = []
    for profile_name, profile in profiles.items():
        for platform_name, variant in profile.get("platforms", {}).items():
            assert "admin" not in variant.get("requires", []), (profile_name, platform_name)
            for step in variant.get("steps", []):
                if "admin" in step.get("requires", []):
                    admin_steps.append((profile_name, platform_name, step["name"], step.get("workflow")))
    assert admin_steps == [
        ("install_smoke", "windows", "windows-installer-native-smoke", "windows-installer-smoke"),
        ("install_smoke", "windows", "windows-installer-wsl-smoke", "windows-installer-smoke"),
        ("install_smoke", "windows", "cli-standalone-windows-smoke", "cli-install-smoke-windows"),
    ]
    runner = (ROOT / "scripts" / "test.py").read_text(encoding="utf-8")
    assert "should_delegate_to_elevated_worker" not in runner
    assert "--stop-broker" not in runner
    assert "submit_workflow(" in runner


def test_broker_state_is_per_checkout_and_nested_elevation_is_rejected(monkeypatch) -> None:
    monkeypatch.delenv("FLASHCLI_ELEVATION_STATE", raising=False)
    monkeypatch.delenv("FLASHCLI_ELEVATION_WORKSPACE_ROOT", raising=False)
    helper = _broker("flashcli_elevated_runner_guard")
    assert ROOT not in helper.STATE_DIR.parents
    assert helper.STATE_DIR.name == hashlib.sha256(
        str(ROOT.resolve()).casefold().encode("utf-8")
    ).hexdigest()[:16]
    monkeypatch.setattr(helper, "is_admin", lambda: True)
    with pytest.raises(RuntimeError, match="nested elevation is forbidden"):
        helper.ensure_worker()
    monkeypatch.setattr(helper, "is_admin", lambda: False)
    monkeypatch.setenv(helper.ADMIN_SESSION_ENV, "active-session")
    with pytest.raises(RuntimeError, match="nested elevation is forbidden"):
        helper.ensure_worker()


def test_broker_accepts_only_registered_profile_args_and_safe_environment() -> None:
    helper = _broker("flashcli_elevated_runner_args")
    assert helper.validate_test_args(["install_smoke", "--with-wsl"]) == ["install_smoke", "--with-wsl"]
    assert helper.validate_test_args(["release"]) == ["release"]
    for invalid in (["--help"], ["gate"], ["install_smoke", "--module", "x"], ["release", "--stop-broker"]):
        with pytest.raises(ValueError):
            helper.validate_test_args(invalid)
    assert "PATH" not in helper.WORKER_ENV_KEYS
    assert "PYTHONPATH" not in helper.WORKER_ENV_KEYS
    clean = helper._safe_env({"PATH": "/evil", "PYTHONSTARTUP": "evil", "FLASHCLI_TEST_PROFILE": "install_smoke"})
    assert clean == {"FLASHCLI_TEST_PROFILE": "install_smoke"}


def test_workflow_registry_uses_fixed_scripts_and_bounded_hyperv_parameters(tmp_path: Path) -> None:
    helper = _broker("flashcli_elevated_runner_registry")
    source = _materialized_fixture(tmp_path)
    request = helper._validate_workflow_request(
        {"workflow": "windows-installer-smoke", "source": str(source), "env": {}, "timeout_s": 60}
    )
    assert request["argv"][-1] == "-InstallSmoke"
    assert request["argv"][request["argv"].index("-File") + 1].endswith("windows_package.ps1")
    native = helper._validate_workflow_request(
        {
            "workflow": "windows-installer-smoke",
            "source": str(source),
            "env": {},
            "flavor": "native",
        }
    )
    assert "-SmokeOnly" in native["argv"]
    assert native["argv"][native["argv"].index("-Flavor") + 1] == "native"
    with pytest.raises(ValueError, match="not registered"):
        helper._validate_workflow_request(
            {"workflow": "arbitrary-command", "source": str(source), "env": {}}
        )
    with pytest.raises(ValueError, match="invalid VM/checkpoint name"):
        helper._validate_workflow_request(
            {
                "workflow": "hyperv-checkpoint-manage",
                "source": str(source),
                "env": {},
                "script": "New-VMCheckpoint.ps1",
                "parameters": {"VMName": "x; calc", "Name": "clean"},
            }
        )
    accepted = helper._validate_workflow_request(
        {
            "workflow": "hyperv-checkpoint-manage",
            "source": str(source),
            "env": {},
            "script": "Restore-VMCheckpoint.ps1",
            "parameters": {"VMName": "FLASHTEST-VHD", "Name": "clean-no-wsl-v3", "NoStart": True},
        }
    )
    status = helper._validate_workflow_request(
        {
            "workflow": "hyperv-vm-status",
            "source": str(source),
            "env": {},
            "parameters": {
                "VMName": "FLASHTEST-VHD",
                "NativeCheckpoint": "clean-no-wsl-v3",
                "WslCheckpoint": "wsl-ready-logon",
            },
        }
    )
    assert status["argv"][status["argv"].index("-File") + 1].endswith("Get-VMStatus.ps1")
    assert status["argv"][status["argv"].index("-VMName") + 1] == "FLASHTEST-VHD"
    assert status["resources"] == ("vm:FLASHTEST-VHD",)
    with pytest.raises(ValueError, match="invalid VM/checkpoint name"):
        helper._validate_workflow_request(
            {
                "workflow": "hyperv-vm-status",
                "source": str(source),
                "env": {},
                "parameters": {"VMName": "x; calc"},
            }
        )
    discover = helper._validate_workflow_request(
        {
            "workflow": "hyperv-vm-discover",
            "source": str(source),
            "env": {},
            "parameters": {
                "NativeCheckpoint": "clean-no-wsl-v3",
                "WslCheckpoint": "wsl-ready-logon",
            },
        }
    )
    assert discover["argv"][discover["argv"].index("-File") + 1].endswith("Find-CleanVMs.ps1")
    assert discover["resources"] == ("vm:hyperv-discovery",)
    with pytest.raises(ValueError, match="unsupported Hyper-V status parameters"):
        helper._validate_workflow_request(
            {
                "workflow": "hyperv-vm-discover",
                "source": str(source),
                "env": {},
                "parameters": {"VMName": "FLASHTEST-VHD"},
            }
        )
    assert accepted["resources"] == ("vm:FLASHTEST-VHD",)
    assert "-NoStart" in accepted["argv"]


def test_ipc_rejects_forged_token_unknown_workflow_and_dead_requester(
    tmp_path: Path, monkeypatch
) -> None:
    helper = _broker("flashcli_elevated_runner_ipc")
    _configure_broker(helper, tmp_path, monkeypatch)
    source = _materialized_fixture(tmp_path)
    token = b"x" * 32
    monkeypatch.setattr(helper, "_run_workflow", lambda request, **kwargs: {"exit_code": 0, "timed_out": False, "cancelled": False, "duration_s": 0.01})
    forged = _one_exchange(
        helper,
        token,
        {"action": "status"},
    )
    # _one_exchange places the same token in the envelope, so use a raw wrong
    # token for the negative authentication case.
    assert forged["ok"] is True
    server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    server.bind(("127.0.0.1", 0))
    server.listen(1)
    port = server.getsockname()[1]
    worker = threading.Thread(
        target=lambda: helper._handle_connection(server.accept()[0], token), daemon=True
    )
    worker.start()
    sock = socket.create_connection(("127.0.0.1", port), timeout=5)
    helper._send_frame(sock, {"version": 1, "token": "00" * 32, "action": "status"})
    response = helper._recv_frame(sock)
    sock.close()
    server.close()
    worker.join(timeout=5)
    assert response == {"ok": False, "error": "authentication failed"}

    request_id = "a" * 32
    unknown = _one_exchange(
        helper,
        token,
        {
            "action": "submit",
            "request_id": request_id,
            "client_pid": os.getpid(),
            "request": {"workflow": "arbitrary", "source": str(source), "env": {}},
        },
    )
    assert unknown["ok"] is False and "not registered" in unknown["error"]
    dead = _one_exchange(
        helper,
        token,
        {
            "action": "submit",
            "request_id": request_id,
            "client_pid": 99999999,
            "request": {"workflow": "windows-installer-smoke", "source": str(source), "env": {}},
        },
    )
    assert dead["ok"] is False and "not alive" in dead["error"]


def test_ipc_submit_cancel_status_and_single_session_status(
    tmp_path: Path, monkeypatch
) -> None:
    helper = _broker("flashcli_elevated_runner_roundtrip")
    _configure_broker(helper, tmp_path, monkeypatch)
    source = _materialized_fixture(tmp_path)
    token = b"y" * 32
    executed = []
    monkeypatch.setattr(
        helper,
        "_run_workflow",
        lambda request, **kwargs: (
            executed.append(request["workflow"])
            or {"exit_code": 7, "timed_out": False, "cancelled": False, "duration_s": 0.02}
        ),
    )
    response = _one_exchange(
        helper,
        token,
        {
            "action": "submit",
            "request_id": "b" * 32,
            "client_pid": os.getpid(),
            "request": {"workflow": "windows-installer-smoke", "source": str(source), "env": {}},
        },
    )
    assert response["ok"] is True
    assert response["result"]["exit_code"] == 7
    assert executed == ["windows-installer-smoke"]
    status = _one_exchange(helper, token, {"action": "status"})
    assert status["ok"] is True and status["running"] == {}

    cancel = helper._Running(threading.Event(), helper._now(), "windows-installer-smoke")
    helper.RUNNING["c" * 32] = cancel
    try:
        cancelled = _one_exchange(helper, token, {"action": "cancel", "request_id": "c" * 32})
        assert cancelled == {"ok": True, "cancelled": "c" * 32}
        assert cancel.cancel.is_set()
    finally:
        helper.RUNNING.clear()


def test_new_elevated_worker_binds_parent_identity_without_inherited_env(
    tmp_path: Path, monkeypatch
) -> None:
    monkeypatch.delenv("FLASHCLI_ELEVATION_STATE", raising=False)
    monkeypatch.delenv("FLASHCLI_ELEVATION_WORKSPACE_ROOT", raising=False)
    parent = _broker("flashcli_elevated_runner_parent_identity")
    state = tmp_path / "original-state"
    workspace = tmp_path / "workspace"
    state.mkdir()
    workspace.mkdir()
    token = b"z" * 32
    (state / "broker.token").write_text(token.hex(), encoding="ascii")
    parent.STATE_DIR = state
    parent.WORKSPACE_ROOT = workspace

    command = parent._worker_arguments(37)
    assert command[:4] == [str(ROOT / "scripts" / "elevated_runner.py"), "--worker", "--self-elevated", "--idle-minutes"]
    assert command[command.index("--state-dir") + 1] == str(state)
    assert command[command.index("--workspace-root") + 1] == str(workspace)

    # A runas child can start without the parent's overridden environment. It
    # must use the command-line identity before it looks for the broker token.
    child = _broker("flashcli_elevated_runner_child_identity")
    assert child.STATE_DIR != state.resolve()
    captured: dict[str, object] = {}

    def capture_worker(idle_minutes: int, self_elevated: bool) -> int:
        captured.update(
            idle_minutes=idle_minutes,
            self_elevated=self_elevated,
            state_dir=child.STATE_DIR,
            token_file=child.TOKEN_FILE,
            token=child._token_bytes(),
            workspace_root=child.WORKSPACE_ROOT,
            env_state=os.environ.get("FLASHCLI_ELEVATION_STATE"),
            env_workspace=os.environ.get("FLASHCLI_ELEVATION_WORKSPACE_ROOT"),
        )
        return 0

    monkeypatch.setattr(child, "_worker_loop", capture_worker)
    monkeypatch.setattr(child.sys, "argv", command)
    assert child.main() == 0
    assert captured == {
        "idle_minutes": 37,
        "self_elevated": True,
        "state_dir": state.resolve(),
        "token_file": state.resolve() / "broker.token",
        "token": token,
        "workspace_root": workspace.resolve(),
        "env_state": str(state.resolve()),
        "env_workspace": str(workspace.resolve()),
    }


def test_self_elevated_worker_requires_explicit_parent_identity(monkeypatch) -> None:
    helper = _broker("flashcli_elevated_runner_identity_required")
    monkeypatch.setattr(
        helper.sys,
        "argv",
        [str(ROOT / "scripts" / "elevated_runner.py"), "--worker", "--self-elevated"],
    )
    with pytest.raises(SystemExit) as exc:
        helper.main()
    assert exc.value.code == 2
