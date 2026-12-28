"""Bounded subprocess execution for test and workflow commands."""

from __future__ import annotations

import os
import signal
import subprocess
import sys
import tempfile
import time
from dataclasses import dataclass
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from tests.support.shell import resolve_bash  # noqa: E402


@dataclass
class StepResult:
    returncode: int
    stdout: str
    stderr: str
    duration_s: float
    timed_out: bool = False
    stalled: bool = False
    resumed: bool = False


def _kill_tree(proc: subprocess.Popen) -> None:
    if os.name == "nt":
        try:
            subprocess.run(
                ["taskkill", "/F", "/T", "/PID", str(proc.pid)],
                capture_output=True,
                timeout=30,
            )
        except (OSError, subprocess.SubprocessError):
            proc.kill()
        return
    try:
        os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
    except (OSError, ProcessLookupError):
        try:
            proc.kill()
        except OSError:
            pass


def _resolve_windows_bash(env: dict[str, str]) -> str:
    """Prefer Git for Windows Bash over the WindowsApps WSL bash stub."""
    return resolve_bash(env)


def _resolve_exec_argv(
    argv: list[str], env: dict[str, str], is_windows: bool | None = None
) -> list[str]:
    out = [str(item) for item in argv]
    if is_windows is None:
        is_windows = os.name == "nt"
    if is_windows and out and out[0] in {"bash", "bash.exe"}:
        resolved = _resolve_windows_bash(env)
        if resolved and resolved != "bash":
            out[0] = resolved
    return out


def _windows_powershell_env(argv: list[str], env: dict[str, str]) -> dict[str, str]:
    """Keep PowerShell 7 module paths from leaking into Windows PowerShell 5.1."""
    if os.name != "nt" or not argv:
        return env
    if Path(argv[0]).name.lower() not in {"powershell", "powershell.exe"}:
        return env
    out = dict(env)
    home = out.get("USERPROFILE") or str(Path.home())
    program_files = out.get("ProgramFiles") or r"C:\Program Files"
    system_root = out.get("SystemRoot") or out.get("SYSTEMROOT") or r"C:\Windows"
    out["PSModulePath"] = os.pathsep.join(
        [
            os.path.join(home, "Documents", "WindowsPowerShell", "Modules"),
            os.path.join(program_files, "WindowsPowerShell", "Modules"),
            os.path.join(
                system_root,
                "System32",
                "WindowsPowerShell",
                "v1.0",
                "Modules",
            ),
        ]
    )
    return out


def run_process(
    argv: list[str],
    env: dict[str, str],
    cwd: Path | None = None,
    timeout: float | None = None,
    stream: bool = False,
    heartbeat_s: float | None = None,
) -> StepResult:
    """Run a command with a hard timeout and visible heartbeat."""
    heartbeat = heartbeat_s
    if heartbeat is None:
        try:
            heartbeat = float(os.environ.get("FLASHCLI_TEST_HEARTBEAT_S", "20") or 20)
        except ValueError:
            heartbeat = 20.0
    heartbeat = max(0.5, heartbeat)
    try:
        stall_s = float(os.environ.get("FLASHCLI_TEST_STALL_S", "600") or 0)
    except ValueError:
        stall_s = 600.0
    stall_s = max(0.0, stall_s)
    exec_argv = _resolve_exec_argv(argv, env)
    env = _windows_powershell_env(exec_argv, env)
    print("+ " + " ".join(str(x) for x in exec_argv), flush=True)
    started = time.monotonic()
    kwargs: dict = {
        "cwd": str(cwd or ROOT),
        "env": env,
        "start_new_session": os.name != "nt",
    }
    log = None
    try:
        if stream:
            proc = subprocess.Popen(exec_argv, **kwargs)
        else:
            log = tempfile.TemporaryFile(mode="w+", encoding="utf-8", errors="replace")
            proc = subprocess.Popen(exec_argv, stdout=log, stderr=subprocess.STDOUT, **kwargs)
    except OSError as exc:
        return StepResult(127, "", str(exc), round(time.monotonic() - started, 2))

    timed_out = False
    stalled = False
    last_size = 0
    last_change = time.monotonic()
    while True:
        elapsed = time.monotonic() - started
        wait = heartbeat
        if timeout:
            remaining = timeout - elapsed
            if remaining <= 0:
                timed_out = True
                _kill_tree(proc)
                break
            wait = min(wait, remaining)
        try:
            proc.wait(timeout=wait)
            break
        except subprocess.TimeoutExpired:
            if stall_s and log is not None:
                size = os.fstat(log.fileno()).st_size
                if size != last_size:
                    last_size = size
                    last_change = time.monotonic()
                elif time.monotonic() - last_change >= stall_s:
                    stalled = True
                    _kill_tree(proc)
                    break
            elapsed = time.monotonic() - started
            if timeout and elapsed >= timeout:
                timed_out = True
                _kill_tree(proc)
                break
            limit = f" / {timeout:.0f}s" if timeout else ""
            print(f"[step] still running after {elapsed:.0f}s{limit}", flush=True)

    if stalled:
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        tail = ""
        if log is not None:
            log.seek(0)
            lines = log.read().splitlines()
            tail = "\n".join(lines[-40:])
        print(
            f"[step] STALL after {stall_s:.0f}s without new output; child process tree killed",
            flush=True,
        )
        if tail:
            print(tail, flush=True)
    if timed_out:
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        print(f"[step] TIMEOUT after {timeout:.0f}s; child process tree killed", flush=True)
    duration = round(time.monotonic() - started, 2)
    output = ""
    if log is not None:
        log.seek(0)
        output = log.read()
        log.close()
    return StepResult(
        returncode=124 if timed_out or stalled else int(proc.returncode or 0),
        stdout=output,
        stderr="",
        duration_s=duration,
        timed_out=timed_out,
        stalled=stalled,
    )


__all__ = [
    "StepResult",
    "run_process",
    "_kill_tree",
    "_resolve_exec_argv",
    "_resolve_windows_bash",
]
