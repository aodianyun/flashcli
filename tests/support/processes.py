"""OS process-tree adapters for integration fixtures.

Business tests start and stop a process tree through these helpers; they never
choose signals, process groups, or Windows taskkill behavior themselves.
"""

from __future__ import annotations

import os
import signal
import subprocess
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
        subprocess.run(
            ["taskkill", "/PID", str(pid), "/T", "/F"],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            check=False,
        )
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
    try:
        proc.wait(timeout=timeout)
        return
    except subprocess.TimeoutExpired:
        pass
    try:
        os.killpg(pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass
    try:
        proc.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=timeout)
