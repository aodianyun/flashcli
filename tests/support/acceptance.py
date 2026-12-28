"""Shared helpers for the integration and end-to-end suites."""

from __future__ import annotations

import json
import os
import platform
import shutil
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

from support.paths import CONFORMANCE_FIXTURES, ROOT
from support.processes import run_managed_command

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


def build_cli_env(home: Path, acceptance_cache: Path) -> dict[str, str]:
    """Build the isolated environment for one CLI acceptance subprocess."""
    from support.capabilities import _python312_binary, prepared_uv_binary
    from support.windows_isolation import WINDOWS_ISOLATION_DEFAULTS

    env = dict(os.environ)
    env.update(WINDOWS_ISOLATION_DEFAULTS)
    env.update(
        {
            "FLASHCLI_HOME": str(home / "home"),
            # Expensive uv/Python downloads are shared in the cache root; the
            # mutable FLASHCLI_HOME above stays test-owned.
            "UV_CACHE_DIR": str(acceptance_cache / "uv"),
            "FLASHCLI_BUNDLE_PIP_SPEC": str(ROOT / "flashcli-bundle"),
            "FLASHCLI_SETUP_PYTHON": sys.executable,
            "FLASHCLI_SKIP_CUDA_USERLAND": "1",
            "FLASHCLI_SKIP_WEIGHTS": "1",
            "FLASHCLI_RUNTIME_ENV_KEY": CELL,
        }
    )
    uv_bin = env.get("FLASHCLI_UV_BIN", "").strip()
    if not uv_bin:
        prepared = prepared_uv_binary()
        if prepared is not None:
            env["FLASHCLI_UV_BIN"] = str(prepared)
    if not env.get("FLASHCLI_PY312_BIN"):
        python312 = _python312_binary()
        if python312:
            env["FLASHCLI_PY312_BIN"] = python312
    return env


def run_cli(binary: Path, env: dict[str, str], *args: str, timeout: int = 600, input: str | None = None):
    command = [str(binary), *args]
    return run_managed_command(
        command,
        timeout=timeout,
        input_text=input,
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
    )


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
