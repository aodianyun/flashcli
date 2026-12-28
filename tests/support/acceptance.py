"""Shared helpers for the integration and end-to-end suites."""

from __future__ import annotations

import json
import os
import platform
import shutil
import signal
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

from support.paths import CONFORMANCE_FIXTURES

FIXTURES = CONFORMANCE_FIXTURES

# Shared integration fixtures must declare an environment cell that matches the
# host interpreter and OS: on Windows the gate runs the host Python (e.g. 3.11)
# natively instead of downloading a Linux-targeted standalone 3.12.
PY_ABI = f"{sys.version_info.major}{sys.version_info.minor:02d}"
_ARCH = platform.machine().lower()
_ARCH = "x86_64" if _ARCH in {"amd64", "x86_64"} else _ARCH
_OS = "windows" if sys.platform == "win32" else "linux"
CELL = f"sm89-cu124-{_OS}-{_ARCH}-py{PY_ABI}"


def prepare_bundle(name: str, home: Path) -> Path:
    """Copy a conformance fixture to a stable path and align it with py312."""
    dest = home / "bundles" / name
    if dest.exists():
        shutil.rmtree(dest)
    shutil.copytree(FIXTURES / name, dest)
    manifest = dest / "flashcli-bundle.json"
    data = json.loads(manifest.read_text(encoding="utf-8"))
    if data.get("format_version", 3) >= 4:
        data.setdefault("defaults", {})["python_abi"] = PY_ABI
        data["environments"] = {CELL: {"runtime": f"runtime/{CELL}"}}
    else:
        data["python_abi"] = PY_ABI
        data["runtime"] = {CELL: f"runtime/{CELL}"}
    manifest.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")
    # Make the bundle complete enough for `bundle validate`: the declared runtime
    # directory exists and weights are present locally.
    (dest / "runtime" / CELL).mkdir(parents=True, exist_ok=True)
    checkpoint = dest / "checkpoint"
    checkpoint.mkdir(exist_ok=True)
    (checkpoint / "model.bin").write_bytes(b"\0" * 16)
    return dest


def _kill_process_tree(proc: subprocess.Popen[str]) -> None:
    if proc.poll() is not None:
        return
    try:
        if os.name == "nt":
            subprocess.run(
                ["taskkill", "/PID", str(proc.pid), "/T", "/F"],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                timeout=30,
            )
        else:
            os.killpg(proc.pid, signal.SIGKILL)
    except (OSError, subprocess.SubprocessError):
        pass
    try:
        proc.wait(timeout=15)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=15)


def run_cli(binary: Path, env: dict[str, str], *args: str, timeout: int = 600, input: str | None = None):
    command = [str(binary), *args]
    proc = subprocess.Popen(
        command,
        env=env,
        stdin=subprocess.PIPE if input is not None else None,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
        start_new_session=os.name != "nt",
    )
    try:
        stdout, stderr = proc.communicate(input=input, timeout=timeout)
    except subprocess.TimeoutExpired as exc:
        _kill_process_tree(proc)
        stdout, stderr = proc.communicate()
        raise subprocess.TimeoutExpired(
            command, timeout, output=stdout, stderr=stderr
        ) from exc
    return subprocess.CompletedProcess(command, int(proc.returncode), stdout, stderr)


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def wait_json(url: str, timeout: float = 30.0, process: subprocess.Popen | None = None) -> dict:
    deadline = time.time() + timeout
    last: Exception | None = None
    while time.time() < deadline:
        if process is not None and process.poll() is not None:
            raise AssertionError(
                f"process exited with code {process.returncode} while waiting for {url}"
            )
        try:
            with urllib.request.urlopen(url, timeout=5) as resp:
                return json.loads(resp.read())
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            last = exc
            time.sleep(0.2)
    raise AssertionError(f"{url} did not become ready: {last}")


def http_json(url: str, payload: dict | None = None, method: str | None = None) -> tuple[int, dict]:
    data = json.dumps(payload).encode() if payload is not None else None
    req = urllib.request.Request(url, data=data, method=method or ("POST" if data else "GET"))
    if data:
        req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, timeout=120) as resp:
            body = resp.read()
            return resp.status, json.loads(body) if body else {}
    except urllib.error.HTTPError as exc:
        body = exc.read()
        return exc.code, json.loads(body) if body else {}
