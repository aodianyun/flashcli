"""Location and activation of the dedicated local test virtual environment."""

from __future__ import annotations

import json
import os
import subprocess
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
TEST_EXTRAS_MODULES = (
    "pytest",
    "pytest_timeout",
    "fastapi",
    "uvicorn",
    "httpx",
    "httpx2",
    "websockets",
    "multipart",
)


def environment_root() -> Path:
    raw = os.environ.get("FLASHCLI_TEST_ENV", "").strip()
    path = Path(raw).expanduser() if raw else ROOT / "dist" / "test-env"
    return path if path.is_absolute() else ROOT / path


def environment_python(root: Path | None = None) -> Path:
    env = root or environment_root()
    if os.name == "nt":
        return env / "Scripts" / "python.exe"
    return env / "bin" / "python"


def missing_modules(
    root: Path | None = None, modules: tuple[str, ...] = TEST_EXTRAS_MODULES
) -> list[str]:
    """Return required modules missing from the dedicated environment."""
    executable = environment_python(root)
    if not executable.is_file():
        return ["python-interpreter", *modules]
    query = """
import importlib
import json
import sys

missing = []
for name in json.loads(sys.argv[1]):
    try:
        importlib.import_module(name)
    except Exception:
        missing.append(name)
print(json.dumps(missing))
"""
    try:
        proc = subprocess.run(
            [str(executable), "-c", query, json.dumps(list(modules))],
            capture_output=True,
            text=True,
            timeout=60,
        )
    except (OSError, subprocess.SubprocessError):
        return ["python-interpreter", *modules]
    if proc.returncode != 0:
        return ["python-interpreter", *modules]
    try:
        value = json.loads(proc.stdout.strip().splitlines()[-1])
    except (ValueError, IndexError):
        return ["python-interpreter", *modules]
    return [str(item) for item in value]


def activate_if_prepared(*, required: bool = False) -> None:
    """Re-exec into the prepared test environment when one is available.

    Execution never creates or repairs this environment. Required entry points
    fail with preparation guidance when it is missing; optional callers keep
    their current interpreter.
    """
    root = environment_root()
    executable = environment_python(root)
    if not executable.is_file():
        if required:
            raise RuntimeError(
                f"dedicated test environment is missing: {root}; run "
                "python scripts/test_env_prepare.py PROFILE"
            )
        return
    activated = os.environ.copy()
    bin_dir = str(executable.parent)
    path = activated.get("PATH", "")
    activated["PATH"] = bin_dir + (os.pathsep + path if path else "")
    activated["VIRTUAL_ENV"] = str(root)
    activated["FLASHCLI_PYTHON"] = str(executable)
    activated["FLASHCLI_SETUP_PYTHON"] = str(executable)
    if Path(sys.prefix).resolve() == root.resolve():
        os.environ["PATH"] = activated["PATH"]
        os.environ["VIRTUAL_ENV"] = activated["VIRTUAL_ENV"]
        os.environ["FLASHCLI_PYTHON"] = activated["FLASHCLI_PYTHON"]
        os.environ["FLASHCLI_SETUP_PYTHON"] = activated["FLASHCLI_SETUP_PYTHON"]
        return
    if os.name == "nt":
        # Windows execv overlays by spawning without inheriting Python's
        # captured handles, which drops output and makes callers return early.
        raise SystemExit(subprocess.call([str(executable), *sys.argv], env=activated))
    os.execve(str(executable), [str(executable), *sys.argv], activated)
