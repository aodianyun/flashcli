"""Runtime cache acceptance: first start builds cache, restart reuses it."""

from __future__ import annotations

import json
from pathlib import Path

from support.acceptance import CELL, PY_ABI, run_cli

RUN_PY = '''import json
import os
from pathlib import Path


class RunEngine:
    def load(self, checkpoint, preset, **options):
        pass

    def predict(self, *, prompt="", **kwargs):
        cache = os.environ.get("FLASHCLI_CACHE_DIR", "")
        cap = os.environ.get("FLASHCLI_CACHE_CAPACITY_BYTES", "")
        had_cache = False
        if cache:
            marker = Path(cache) / "derived.bin"
            had_cache = marker.exists()
            if not had_cache:
                Path(cache).mkdir(parents=True, exist_ok=True)
                marker.write_text("built", encoding="utf-8")
        result = {
            "echo": prompt,
            "cache_dir": cache,
            "capacity": cap,
            "had_cache": had_cache,
        }
        print(json.dumps(result), flush=True)
        return result
'''


def _write_cache_bundle(root: Path) -> Path:
    root.mkdir(parents=True, exist_ok=True)
    (root / "runtime" / CELL).mkdir(parents=True, exist_ok=True)
    (root / "checkpoint").mkdir(parents=True, exist_ok=True)
    (root / "checkpoint" / "model.bin").write_bytes(b"\0" * 16)
    (root / "run.py").write_text(RUN_PY, encoding="utf-8")
    manifest = {
        "format": "flashcli-model-bundle",
        "format_version": 4,
        "protocol_version": 1,
        "name": "cache_demo",
        "defaults": {
            "python_abi": PY_ABI,
            "python_dependencies": {"torch": False, "pip": []},
            "entry": {
                "run": {"kind": "python", "module": "run", "attr": "RunEngine"},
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


def _result(proc) -> dict:
    """Extract the final JSON result line; runtime logs may precede it."""
    for line in reversed(proc.stdout.splitlines()):
        candidate = line.strip()
        if candidate.startswith("{"):
            return json.loads(candidate)
    raise AssertionError(f"no JSON result in stdout:\n{proc.stdout}\nstderr:\n{proc.stderr}")


def test_runtime_cache_first_start_and_restart(
    flashcli_bin: Path, cli_env: dict[str, str], tmp_path: Path
) -> None:
    bundle = _write_cache_bundle(tmp_path / "cache_demo")
    env = dict(cli_env)
    env["FLASHCLI_HOME"] = str(tmp_path / "home")
    env.pop("FLASHCLI_MODELS_DIR", None)

    first = run_cli(flashcli_bin, env, "run", str(bundle), "--prompt", "first")
    assert first.returncode == 0, first.stderr
    out1 = _result(first)
    assert out1["echo"] == "first"
    assert out1["capacity"] == "1024"
    cache_dir = Path(out1["cache_dir"])
    assert cache_dir.is_dir()
    assert (cache_dir / "derived.bin").read_text(encoding="utf-8") == "built"
    assert "models" in cache_dir.parts and "derived" in cache_dir.parts
    assert out1["had_cache"] is False

    second = run_cli(flashcli_bin, env, "run", str(bundle), "--prompt", "second")
    assert second.returncode == 0, second.stderr
    out2 = _result(second)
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
    out3 = _result(third)
    assert out3["had_cache"] is False
    assert out3["cache_dir"] == out1["cache_dir"]
