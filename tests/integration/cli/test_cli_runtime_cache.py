"""Runtime cache acceptance: first start builds cache, restart reuses it."""

from __future__ import annotations

import json
from pathlib import Path

from support.acceptance import CELL, run_cli


def _write_cache_bundle(root: Path) -> Path:
    root.mkdir(parents=True, exist_ok=True)
    (root / "bin").mkdir(exist_ok=True)
    (root / "runtime" / CELL).mkdir(parents=True, exist_ok=True)
    script = root / "bin" / "cache_echo.py"
    script.write_text(
        """#!/usr/bin/env python3
import json
import os
import sys
from pathlib import Path

cache = os.environ.get("FLASHCLI_CACHE_DIR", "")
cap = os.environ.get("FLASHCLI_CACHE_CAPACITY_BYTES", "")
env_cache = os.environ.get("FIXTURE_ENV_CACHE", "")
had_cache = False
if cache:
    marker = Path(cache) / "derived.bin"
    had_cache = marker.exists()
    if not had_cache:
        Path(cache).mkdir(parents=True, exist_ok=True)
        marker.write_text("built", encoding="utf-8")


def emit(obj):
    sys.stdout.write(json.dumps(obj, separators=(",", ":")) + "\\n")
    sys.stdout.flush()


emit({"v": 1, "op": "ready", "payload": {"cache_dir": cache}})
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    req = json.loads(line)
    op = req.get("op")
    if op == "run":
        prompt = (req.get("payload") or {}).get("prompt", "")
        emit({
            "v": 1,
            "id": req.get("id"),
            "ok": True,
            "payload": {
                "echo": prompt,
                "cache_dir": cache,
                "capacity": cap,
                "env_cache": env_cache,
                "had_cache": had_cache,
            },
        })
    elif op == "shutdown":
        emit({"v": 1, "id": req.get("id"), "ok": True, "payload": {}})
        break
    else:
        emit({"v": 1, "id": req.get("id"), "ok": False, "error": {"code": 2, "message": "unsupported"}})
""",
        encoding="utf-8",
    )
    script.chmod(0o755)
    manifest = {
        "format": "flashcli-model-bundle",
        "format_version": 4,
        "protocol_version": 1,
        "exec_protocol_version": 1,
        "name": "cache_demo",
        "defaults": {
            "entry": {
                "kind": "native-exec",
                "native": {
                    "command": ["bin/cache_echo.py"],
                    "transport": "stdio",
                    "env": {"FIXTURE_ENV_CACHE": "{cache_dir}/env"},
                },
                "run": {"kind": "native-exec"},
            },
            "runtime_cache": {"capacity_bytes": 1024},
            "run_options": [
                {
                    "name": "prompt",
                    "type": "string",
                    "default": "hello",
                    "help": "Text to echo.",
                    "phase": "predict",
                }
            ],
        },
        "environments": {CELL: {"runtime": f"runtime/{CELL}"}},
    }
    (root / "flashcli-bundle.json").write_text(
        json.dumps(manifest, indent=2) + "\n", encoding="utf-8"
    )
    return root


def test_runtime_cache_first_start_and_restart(
    flashcli_bin: Path, cli_env: dict[str, str], tmp_path: Path
) -> None:
    bundle = _write_cache_bundle(tmp_path / "cache_demo")
    env = dict(cli_env)
    env["FLASHCLI_HOME"] = str(tmp_path / "home")
    env.pop("FLASHCLI_MODELS_DIR", None)

    first = run_cli(flashcli_bin, env, "run", str(bundle), "--prompt", "first")
    assert first.returncode == 0, first.stderr
    out1 = json.loads(first.stdout)
    assert out1["echo"] == "first"
    assert out1["capacity"] == "1024"
    cache_dir = Path(out1["cache_dir"])
    assert cache_dir.is_dir()
    assert (cache_dir / "derived.bin").read_text(encoding="utf-8") == "built"
    assert out1["env_cache"] == str(cache_dir / "env")
    assert "models" in cache_dir.parts and "derived" in cache_dir.parts
    assert out1["had_cache"] is False

    second = run_cli(flashcli_bin, env, "run", str(bundle), "--prompt", "second")
    assert second.returncode == 0, second.stderr
    out2 = json.loads(second.stdout)
    assert out2["echo"] == "second"
    assert out2["cache_dir"] == out1["cache_dir"]
    assert out2["had_cache"] is True

    show = run_cli(flashcli_bin, env, "models", "show", str(bundle))
    assert show.returncode == 0, show.stderr
    assert "runtime_cache:" in show.stdout
    assert "status: ok" in show.stdout
    assert "capacity: 1.0 KiB" in show.stdout

    clean = run_cli(
        flashcli_bin, env, "bundle", "clean", "--runtime-cache", "--yes"
    )
    assert clean.returncode == 0, clean.stderr
    assert not cache_dir.exists()

    third = run_cli(flashcli_bin, env, "run", str(bundle), "--prompt", "third")
    assert third.returncode == 0, third.stderr
    out3 = json.loads(third.stdout)
    assert out3["had_cache"] is False
    assert out3["cache_dir"] == out1["cache_dir"]
