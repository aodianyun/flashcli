"""OS process-tree adapters for integration fixtures.

Business tests start and stop a process tree through these helpers; they never
choose signals, process groups, or Windows taskkill behavior themselves.
"""

from __future__ import annotations

import os
import signal
import subprocess
import time
from typing import Any


def start_managed_process(argv: list[str], **kwargs: Any) -> subprocess.Popen:
    """Start a process whose children can be reaped as one tree."""
    if os.name == "nt":
        kwargs.setdefault("creationflags", subprocess.CREATE_NEW_PROCESS_GROUP)
    else:
        kwargs.setdefault("start_new_session", True)
    return subprocess.Popen(argv, **kwargs)


def stop_process_tree(proc: subprocess.Popen, timeout: float = 10.0) -> None:
    """Stop a process and all descendants without leaving cache-lock holders."""
    pid = proc.pid
    if os.name == "nt":
        try:
            subprocess.run(
                ["taskkill", "/PID", str(pid), "/T", "/F"],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                check=False,
                timeout=timeout,
            )
        except (OSError, subprocess.SubprocessError):
            pass
        try:
            proc.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=timeout)
        return
    try:
        os.killpg(pid, signal.SIGTERM)
    except (ProcessLookupError, PermissionError):
        pass
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        proc.poll()
        try:
            os.killpg(pid, 0)
        except ProcessLookupError:
            break
        time.sleep(0.05)
    else:
        try:
            os.killpg(pid, signal.SIGKILL)
        except (ProcessLookupError, PermissionError):
            pass
    try:
        proc.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=timeout)


def run_managed_command(
    argv: list[str],
    *,
    timeout: float,
    input_text: str | None = None,
    **kwargs: Any,
) -> subprocess.CompletedProcess:
    """Run one bounded command and always reap its complete process tree."""
    if input_text is not None:
        kwargs.setdefault("stdin", subprocess.PIPE)
    proc = start_managed_process(argv, **kwargs)
    try:
        stdout, stderr = proc.communicate(input=input_text, timeout=timeout)
    except subprocess.TimeoutExpired as exc:
        stop_process_tree(proc, timeout=15)
        stdout, stderr = proc.communicate()
        raise subprocess.TimeoutExpired(
            argv, timeout, output=stdout, stderr=stderr
        ) from exc
    return subprocess.CompletedProcess(argv, int(proc.returncode), stdout, stderr)
