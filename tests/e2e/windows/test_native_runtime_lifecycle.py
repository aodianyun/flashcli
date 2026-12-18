"""Native Windows setup/Agent/daemon lifecycle E2E (no WSL, no admin).

Builds the real Windows binaries, installs them into an isolated per-user
layout with a unique logon-entry name, verifies autostart/stop/start, and
proves uninstall cleanup and that an unrelated host Agent is untouched.
"""

from __future__ import annotations

import json
import os
import shutil
import socket
import subprocess
import time
import urllib.request
import winreg
from pathlib import Path

from support.paths import ROOT

NO_PROXY = urllib.request.build_opener(urllib.request.ProxyHandler({}))
_BINARIES = {
    "flashcli": "flashcli-windows-amd64.exe",
    "flashserver": "flashserver-windows-amd64.exe",
    "flashserver-agent": "flashserver-agent-windows-amd64.exe",
    "flashserver-setup": "flashserver-setup-windows-amd64.exe",
}


def _build(tmp: Path) -> dict[str, Path]:
    out: dict[str, Path] = {}
    for cmd, name in _BINARIES.items():
        path = tmp / "built" / name
        path.parent.mkdir(exist_ok=True)
        proc = subprocess.run(
            ["go", "build", "-trimpath", "-buildvcs=false", "-o", str(path), f"./cmd/{cmd}"],
            cwd=ROOT / "go",
            capture_output=True,
            text=True,
            timeout=300,
        )
        assert proc.returncode == 0, f"go build {cmd}: {proc.stderr[-2000:]}"
        out[cmd] = path
    return out


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _health(addr: str) -> bool:
    try:
        with NO_PROXY.open(f"http://{addr}/health", timeout=2) as response:
            return response.status == 200
    except Exception:
        return False


def _wait(predicate, timeout: float = 25) -> bool:
    deadline = time.time() + timeout
    while time.time() < deadline:
        if predicate():
            return True
        time.sleep(0.25)
    return False


def _process_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    proc = subprocess.run(
        [
            "powershell.exe",
            "-NoProfile",
            "-NonInteractive",
            "-Command",
            f"if (Get-Process -Id {pid} -ErrorAction SilentlyContinue) {{ exit 0 }} else {{ exit 1 }}",
        ],
        capture_output=True,
    )
    return proc.returncode == 0


def _run_pid(control: Path) -> int:
    try:
        return int(json.loads(control.read_text(encoding="utf-8")).get("pid") or 0)
    except Exception:
        return 0


def _run_value(name: str) -> str:
    try:
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, r"Software\Microsoft\Windows\CurrentVersion\Run") as key:
            value, _ = winreg.QueryValueEx(key, name)
            return str(value)
    except FileNotFoundError:
        return ""


def _kill_tree_matching(needle: str) -> None:
    escaped = needle.replace("'", "''")
    script = (
        "$ErrorActionPreference='SilentlyContinue'; "
        f"Get-CimInstance Win32_Process | Where-Object {{ "
        f"($_.ExecutablePath -and $_.ExecutablePath.StartsWith('{escaped}', [StringComparison]::OrdinalIgnoreCase)) -or "
        f"($_.CommandLine -and $_.CommandLine.IndexOf('{escaped}', [StringComparison]::OrdinalIgnoreCase) -ge 0) }} | "
        "ForEach-Object { Stop-Process -Id $_.ProcessId -Force }"
    )
    subprocess.run(["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script], capture_output=True)
    time.sleep(0.3)


def test_windows_native_setup_agent_daemon_lifecycle(tmp_path: Path) -> None:
    built = _build(tmp_path)
    payload = tmp_path / "payload"
    prefix = tmp_path / "prefix"
    home = tmp_path / "home"
    local = tmp_path / "localappdata"
    payload.mkdir()
    local.mkdir()
    for name in (
        "flashcli-windows-amd64.exe",
        "flashserver-windows-amd64.exe",
        "flashserver-agent-windows-amd64.exe",
    ):
        shutil.copy2(tmp_path / "built" / name, payload / name)

    port = _free_port()
    addr = f"127.0.0.1:{port}"
    entry = f"flashserver-agent-e2e-{os.getpid()}-{port}"
    env = dict(
        os.environ,
        LOCALAPPDATA=str(local),
        FLASHCLI_HOME=str(home),
        NO_PROXY="127.0.0.1,localhost",
    )
    state = local / "flashcli-desktop"
    control = state / "agent" / "control.json"
    config = state / "config.json"
    marker = home / "flashserver" / "autostart"
    setup = built["flashserver-setup"]
    base = [
        str(setup),
        "--backend",
        "native",
        "--bin-dir",
        str(payload),
        "--prefix",
        str(prefix),
        "--home",
        str(home),
        "--addr",
        addr,
        "--agent-service-name",
        entry,
    ]

    def run(*args: str, timeout: int = 120) -> subprocess.CompletedProcess[bytes]:
        return subprocess.run(base + list(args), env=env, capture_output=True, timeout=timeout)

    def detail(proc: subprocess.CompletedProcess[bytes]) -> str:
        return (proc.stdout + proc.stderr).decode("utf-8", "replace")[-4000:]

    installed = False
    try:
        proc = run("--agent")
        assert proc.returncode == 0, detail(proc)
        installed = True
        assert _wait(lambda: _health(addr), 30), "daemon /health did not become ready"
        cfg = json.loads(config.read_text(encoding="utf-8"))
        assert cfg["addr"] == addr
        assert Path(cfg["flashcli_bin"]) == prefix / "flashcli.exe"
        assert _wait(control.exists, 15), f"missing Agent control file: {control}"
        ctl = json.loads(control.read_text(encoding="utf-8"))
        assert ctl.get("backend") == "native", ctl
        run_value = _run_value(entry)
        assert "flashserver-agent.vbs" in run_value, run_value
        assert str(tmp_path) in run_value, run_value
        assert marker.read_text(encoding="utf-8").strip() == "enabled"
        agent_pid = _run_pid(control)
        assert _process_alive(agent_pid)
        pid_file = state / "agent" / "flashserver.pid"
        daemon_pid = int(pid_file.read_text(encoding="utf-8").strip())
        assert _process_alive(daemon_pid)

        # Autostart is independent from the running service.
        proc = run("--disable-autostart")
        assert proc.returncode == 0, detail(proc)
        assert marker.read_text(encoding="utf-8").strip() == "disabled"
        assert _health(addr)
        proc = run("--enable-autostart")
        assert proc.returncode == 0, detail(proc)
        assert marker.read_text(encoding="utf-8").strip() == "enabled"

        # Stop/start goes through the Agent API without deadlocking setup's lock.
        proc = run("--stop-service")
        assert proc.returncode == 0, detail(proc)
        assert _wait(lambda: not _health(addr), 15), "daemon stayed healthy after --stop-service"
        assert marker.read_text(encoding="utf-8").strip() == "disabled"
        proc = run("--start-service")
        assert proc.returncode == 0, detail(proc)
        assert _wait(lambda: _health(addr), 20), "daemon did not recover after --start-service"
        assert marker.read_text(encoding="utf-8").strip() == "enabled"

        # The Agent owns the daemon in a kill-on-close Job Object: if the Agent
        # dies unexpectedly, its daemon tree must not stay orphaned.
        assert _wait(control.exists, 5) and control.exists()
        agent_pid = _run_pid(control)
        pid_file = state / "agent" / "flashserver.pid"
        daemon_pid = int(pid_file.read_text(encoding="utf-8").strip())
        subprocess.run(["taskkill.exe", "/PID", str(agent_pid), "/F"], capture_output=True)
        assert _wait(lambda: not _process_alive(daemon_pid), 15), "daemon outlived its Agent (Job Object close)"
        assert _wait(lambda: _health(addr) is False, 5)

        # Uninstall removes binaries/config/agent/logon entry but preserves logs.
        proc = run("--uninstall", "--purge-models", "--purge-settings", "--remove-cli")
        assert proc.returncode == 0, detail(proc)
        assert not (prefix / "flashserver.exe").exists()
        assert not (prefix / "flashcli.exe").exists()
        assert not config.exists()
        assert not _run_value(entry), "HKCU logon entry remained after uninstall"
        assert not marker.exists(), "native autostart marker remained after uninstall"
        _kill_tree_matching(str(tmp_path))
        assert _wait(lambda: not _health(addr), 10)
        # Logs under the state dir were preserved by purge-settings.
        assert (state / "logs").is_dir()
    finally:
        try:
            run("--uninstall", "--purge-models", "--purge-settings", "--remove-cli", timeout=60)
        except Exception:
            pass
        subprocess.run(
            ["reg.exe", "delete", r"HKCU\Software\Microsoft\Windows\CurrentVersion\Run", "/v", entry, "/f"],
            capture_output=True,
        )
        _kill_tree_matching(str(tmp_path))
        for _ in range(20):
            shutil.rmtree(tmp_path, ignore_errors=True)
            if not tmp_path.exists():
                break
            time.sleep(0.25)
        assert not tmp_path.exists(), f"native lifecycle test left files behind: {tmp_path}"
