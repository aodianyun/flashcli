"""POSIX executable fixture round trip for the bundle execution ABI.

The real shell-based exec_echo fixture is Linux/POSIX-only; Windows native-exec
fails closed and is covered by the native Windows fail-closed acceptance.
"""

from __future__ import annotations

import json
import os
import subprocess
from pathlib import Path

FIXTURES = Path(__file__).resolve().parent / "fixtures"


def test_exec_echo_ndjson_roundtrip() -> None:
    exe = FIXTURES / "exec_echo" / "bin" / "exec_echo"
    env = dict(os.environ, FLASHCLI_CHECKPOINT="/tmp/ckpt", FLASHCLI_BUNDLE_ROOT=str(exe.parents[1]))
    proc = subprocess.Popen(
        [str(exe)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        bufsize=1,
        env=env,
    )
    try:
        ready = json.loads(proc.stdout.readline())
        assert ready["op"] == "ready"
        assert ready["payload"]["checkpoint"] == "/tmp/ckpt"

        proc.stdin.write(json.dumps({"v": 1, "id": 1, "op": "run", "payload": {"prompt": "hello"}}) + "\n")
        proc.stdin.flush()
        resp = json.loads(proc.stdout.readline())
        assert resp == {"v": 1, "id": 1, "ok": True, "payload": {"echo": "hello"}}

        proc.stdin.write(json.dumps({"v": 1, "id": 2, "op": "shutdown", "payload": {}}) + "\n")
        proc.stdin.flush()
        assert proc.wait(timeout=10) == 0
    finally:
        if proc.poll() is None:
            proc.kill()
